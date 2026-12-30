// Copyright 2022 FairwindsOps, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package validator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/qri-io/jsonschema"
	"github.com/sirupsen/logrus"
	"github.com/thoas/go-funk"
	corev1 "k8s.io/api/core/v1"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/fairwindsops/polaris/pkg/config"
	"github.com/fairwindsops/polaris/pkg/kube"
)

type schemaTestCase struct {
	Target           config.TargetKind
	Resource         kube.GenericResource
	IsInitContainer  bool
	Container        *corev1.Container
	ResourceProvider *kube.ResourceProvider
}

// ShortString supplies some fields of a schemaTestCase suitable for brief
// output.
func (s schemaTestCase) ShortString() string {
	var msg strings.Builder
	targetStr := s.Target
	if targetStr != "" {
		msg.WriteString("target=" + string(targetStr) + ", ")
	}
	ns := s.Resource.ObjectMeta.GetNamespace()
	if ns != "" {
		msg.WriteString("namespace=" + ns + ", ")
	}
	msg.WriteString("resource=" + s.Resource.Kind + "/" + s.Resource.ObjectMeta.GetName())
	if s.Target == config.TargetContainer {
		msg.WriteString(", container=" + s.Container.Name)
	}
	return msg.String()
}

func resolveCheck(conf *config.Configuration, checkID string, test schemaTestCase) (*config.SchemaCheck, error) {
	if !conf.DisallowExemptions &&
		!conf.DisallowAnnotationExemptions &&
		hasExemptionAnnotation(test.Resource.ObjectMeta, checkID) {
		return nil, nil
	}
	check, ok := conf.CustomChecks[checkID]
	if !ok {
		check, ok = config.BuiltInChecks[checkID]
	}
	if !ok {
		return nil, fmt.Errorf("check %s not found", checkID)
	}

	containerName := ""
	if test.Container != nil {
		containerName = test.Container.Name
	}
	if !conf.IsActionable(check.ID, test.Resource.ObjectMeta, containerName) {
		return nil, nil
	}
	if !check.IsActionable(test.Target, test.Resource.Kind, test.IsInitContainer) {
		return nil, nil
	}
	templateInput, err := getTemplateInput(test)
	if err != nil {
		return nil, err
	}
	checkPtr, err := check.TemplateForResource(templateInput)
	if err != nil {
		return nil, err
	}
	return checkPtr, nil
}

// getTemplateInput augments a schemaTestCase.Resource.Resource.Object with
// Polaris built-in variables. The result can be used as input for
// CheckSchema.TemplateForResource().
func getTemplateInput(test schemaTestCase) (map[string]any, error) {
	templateInput := test.Resource.Resource.Object
	if templateInput == nil {
		return nil, nil
	}
	if test.Target == config.TargetPodSpec || test.Target == config.TargetContainer {
		podSpecMap, err := kube.SerializePodSpec(test.Resource.PodSpec)
		if err != nil {
			return nil, err
		}
		err = unstructured.SetNestedMap(templateInput, podSpecMap, "Polaris", "PodSpec")
		if err != nil {
			return nil, err
		}
		podTemplateMap, ok := test.Resource.PodTemplate.(map[string]any)
		if ok {
			err := unstructured.SetNestedMap(templateInput, podTemplateMap, "Polaris", "PodTemplate")
			if err != nil {
				return nil, err
			}
		}
		if test.Target == config.TargetContainer {
			containerMap, err := kube.SerializeContainer(test.Container)
			if err != nil {
				return nil, err
			}
			err = unstructured.SetNestedMap(templateInput, containerMap, "Polaris", "Container")
			if err != nil {
				return nil, err
			}
		}
	}
	logrus.Debugf("the go template input for schema test-case %s is: %v", test.ShortString(), templateInput)
	return templateInput, nil
}

func makeResult(conf *config.Configuration, check *config.SchemaCheck, passes bool, issues []jsonschema.KeyError) ResultMessage {
	result := ResultMessage{
		ID:       check.ID,
		Severity: conf.Checks[check.ID],
		Category: check.Category,
		Success:  passes,
		// FIXME: need to fix the tests before adding Details from issues
	}
	if passes {
		result.Message = check.SuccessMessage
	} else {
		result.Message = check.FailureMessage
	}
	return result
}

const exemptionAnnotationKey = "polaris.fairwinds.com/exempt"
const exemptionAnnotationPattern = "polaris.fairwinds.com/%s-exempt"

func hasExemptionAnnotation(objMeta metaV1.Object, checkID string) bool {
	annot := objMeta.GetAnnotations()
	val := annot[exemptionAnnotationKey]
	if strings.ToLower(val) == "true" {
		return true
	}
	checkKey := fmt.Sprintf(exemptionAnnotationPattern, checkID)
	val = annot[checkKey]
	return strings.ToLower(val) == "true"
}

// ApplyAllSchemaChecksToResourceProvider applies all available checks to a ResourceProvider
func ApplyAllSchemaChecksToResourceProvider(ctx context.Context, conf *config.Configuration, resourceProvider *kube.ResourceProvider) ([]Result, error) {
	results := []Result{}
	if resourceProvider == nil {
		return nil, errors.New("no resource provider set, cannot apply schema checks")
	}
	for _, resources := range resourceProvider.Resources {
		kindResults, err := ApplyAllSchemaChecksToAllResources(ctx, conf, resourceProvider, resources)
		if err != nil {
			return results, err
		}
		results = append(results, kindResults...)
	}
	return results, nil
}

// ApplyAllSchemaChecksToAllResources applies available checks to a list of resources
func ApplyAllSchemaChecksToAllResources(ctx context.Context, conf *config.Configuration, resourceProvider *kube.ResourceProvider, resources []kube.GenericResource) ([]Result, error) {
	results := []Result{}
	for _, resource := range resources {
		result, err := ApplyAllSchemaChecks(ctx, conf, resourceProvider, resource)
		if err != nil {
			return results, err
		}
		// Manifests created with kubectl create can set metadata.generateName and
		// leave metadata.name empty. Report them under the generateName prefix
		// instead of dropping every finding for them.
		if result.Name == "" {
			result.Name = resource.ObjectMeta.GetGenerateName()
		}
		if result.Kind != "" && result.Name != "" {
			results = append(results, result)
		}
	}
	return results, nil
}

// ApplyAllSchemaChecks applies available checks to a single resource
func ApplyAllSchemaChecks(ctx context.Context, conf *config.Configuration, resourceProvider *kube.ResourceProvider, resource kube.GenericResource) (Result, error) {
	if resource.PodSpec == nil {
		return applyNonControllerSchemaChecks(ctx, conf, resourceProvider, resource)
	}
	return applyControllerSchemaChecks(ctx, conf, resourceProvider, resource)
}

func applyNonControllerSchemaChecks(ctx context.Context, conf *config.Configuration, resourceProvider *kube.ResourceProvider, resource kube.GenericResource) (Result, error) {
	finalResult := Result{
		Kind:      resource.Kind,
		Name:      resource.ObjectMeta.GetName(),
		Namespace: resource.ObjectMeta.GetNamespace(),
	}
	resultSet, err := applyTopLevelSchemaChecks(ctx, conf, resourceProvider, resource, false)
	finalResult.Results = resultSet
	return finalResult, err
}

func applyControllerSchemaChecks(ctx context.Context, conf *config.Configuration, resourceProvider *kube.ResourceProvider, resource kube.GenericResource) (Result, error) {
	finalResult := Result{
		Kind:      resource.Kind,
		Name:      resource.ObjectMeta.GetName(),
		Namespace: resource.ObjectMeta.GetNamespace(),
	}
	resultSet, err := applyTopLevelSchemaChecks(ctx, conf, resourceProvider, resource, true)
	if err != nil {
		return finalResult, err
	}
	finalResult.Results = resultSet

	nonControllerResults, err := applyTopLevelSchemaChecks(ctx, conf, resourceProvider, resource, false)
	if err != nil {
		return finalResult, err
	}
	for key, val := range nonControllerResults {
		if _, ok := finalResult.Results[key]; ok {
			return finalResult, errors.New("duplicate finding for check " + key)
		}
		finalResult.Results[key] = val
	}

	podRS, err := applyPodSchemaChecks(ctx, conf, resourceProvider, resource)
	if err != nil {
		return finalResult, err
	}
	podRes := PodResult{
		Results:          podRS,
		ContainerResults: []ContainerResult{},
	}
	finalResult.PodResult = &podRes

	for _, container := range resource.PodSpec.InitContainers {
		results, err := applyContainerSchemaChecks(ctx, conf, resourceProvider, resource, &container, true)
		if err != nil {
			return finalResult, err
		}
		cRes := ContainerResult{
			Name:    container.Name,
			Results: results,
		}
		podRes.ContainerResults = append(podRes.ContainerResults, cRes)
	}
	for _, container := range resource.PodSpec.Containers {
		results, err := applyContainerSchemaChecks(ctx, conf, resourceProvider, resource, &container, false)
		if err != nil {
			return finalResult, err
		}
		cRes := ContainerResult{
			Name:    container.Name,
			Results: results,
		}
		podRes.ContainerResults = append(podRes.ContainerResults, cRes)
	}

	return finalResult, nil
}

func applyTopLevelSchemaChecks(ctx context.Context, conf *config.Configuration, resources *kube.ResourceProvider, res kube.GenericResource, isController bool) (ResultSet, error) {
	test := schemaTestCase{
		ResourceProvider: resources,
		Resource:         res,
	}
	if isController {
		test.Target = config.TargetController
	}
	return applySchemaChecks(ctx, conf, test)
}

func applyPodSchemaChecks(ctx context.Context, conf *config.Configuration, resources *kube.ResourceProvider, controller kube.GenericResource) (ResultSet, error) {
	test := schemaTestCase{
		Target:           config.TargetPodSpec,
		ResourceProvider: resources,
		Resource:         controller,
	}
	return applySchemaChecks(ctx, conf, test)
}

func applyContainerSchemaChecks(ctx context.Context, conf *config.Configuration, resources *kube.ResourceProvider, controller kube.GenericResource, container *corev1.Container, isInit bool) (ResultSet, error) {
	test := schemaTestCase{
		Target:           config.TargetContainer,
		ResourceProvider: resources,
		Resource:         controller,
		Container:        container,
		IsInitContainer:  isInit,
	}
	return applySchemaChecks(ctx, conf, test)
}

func applySchemaChecks(ctx context.Context, conf *config.Configuration, test schemaTestCase) (ResultSet, error) {
	results := ResultSet{}
	checkIDs := getSortedKeys(conf.Checks)
	for _, checkID := range checkIDs {
		result, err := applySchemaCheck(ctx, conf, checkID, test)
		if err != nil {
			return results, err
		}
		if result != nil {
			results[checkID] = *result
		}
	}
	return results, nil
}

func applySchemaCheck(ctx context.Context, conf *config.Configuration, checkID string, test schemaTestCase) (*ResultMessage, error) {
	check, err := resolveCheck(conf, checkID, test)
	if err != nil {
		return nil, err
	} else if check == nil {
		return nil, nil
	}
	var passes bool
	var issues []jsonschema.KeyError
	var prefix string
	emptyValidator := true
	validatorBytes, err := json.Marshal(check.Validator)
	if err != nil {
		return nil, err
	}
	if string(validatorBytes) != "" && string(validatorBytes) != "null" && string(validatorBytes) != "{}" {
		emptyValidator = false
	}
	if check.SchemaTarget != "" {
		if check.SchemaTarget == config.TargetPodSpec && check.Target == config.TargetContainer {
			podCopy := *test.Resource.PodSpec
			podCopy.InitContainers = []corev1.Container{}
			podCopy.Containers = []corev1.Container{*test.Container}
			var containerIndex int
			if !test.IsInitContainer {
				containerIndex = funk.IndexOf(test.Resource.PodSpec.Containers, func(value corev1.Container) bool {
					return value.Name == test.Container.Name
				})
			} else {
				containerIndex = funk.IndexOf(test.Resource.PodSpec.InitContainers, func(value corev1.Container) bool {
					return value.Name == test.Container.Name
				})
			}
			prefix = getJSONSchemaPrefix(test.Resource.Kind)
			if prefix != "" {
				if test.IsInitContainer {
					prefix += "/initContainers/" + strconv.Itoa(containerIndex)
				} else {
					prefix += "/containers/" + strconv.Itoa(containerIndex)
				}
			}
			passes, issues, err = check.CheckPodSpec(ctx, &podCopy)
		} else {
			return nil, fmt.Errorf("unknown combination of target (%s) and schema target (%s)", check.Target, check.SchemaTarget)
		}
	} else if check.Target == config.TargetPodSpec {
		passes, issues, err = check.CheckPodSpec(ctx, test.Resource.PodSpec)
		prefix = getJSONSchemaPrefix(test.Resource.Kind)
	} else if check.Target == config.TargetPodTemplate {
		passes, issues, err = check.CheckPodTemplate(ctx, test.Resource.PodTemplate)
		prefix = getJSONSchemaPrefix(test.Resource.Kind)
	} else if check.Target == config.TargetContainer {
		var containerIndex int
		if !test.IsInitContainer {
			containerIndex = funk.IndexOf(test.Resource.PodSpec.Containers, func(value corev1.Container) bool {
				return value.Name == test.Container.Name
			})
		} else {
			containerIndex = funk.IndexOf(test.Resource.PodSpec.InitContainers, func(value corev1.Container) bool {
				return value.Name == test.Container.Name
			})
		}
		prefix = getJSONSchemaPrefix(test.Resource.Kind)
		if prefix != "" {
			if test.IsInitContainer {
				prefix += "/initContainers/" + strconv.Itoa(containerIndex)
			} else {
				prefix += "/containers/" + strconv.Itoa(containerIndex)
			}
		}
		passes, issues, err = check.CheckContainer(ctx, test.Container)
	} else if !emptyValidator {
		passes, issues, err = check.CheckObject(ctx, test.Resource.Resource.Object)
	} else if validatorMapper[checkID] != nil {
		passes, issues, err = validatorMapper[checkID](test)
	} else {
		passes, issues, err = true, []jsonschema.KeyError{}, nil
	}
	if err != nil {
		return nil, err
	}
	for groupkind := range check.AdditionalValidators {
		if !passes {
			break
		}
		if test.ResourceProvider == nil {
			logrus.Warnf("no ResourceProvider available, check %s will not work in this context (e.g. admission control)", checkID)
			break
		}
		resources := test.ResourceProvider.Resources[groupkind]
		namespace := test.Resource.ObjectMeta.GetNamespace()
		if test.Resource.Kind == "Namespace" {
			namespace = test.Resource.ObjectMeta.GetName()
		} else {
			namespace = effectiveNamespace(test.Resource.Kind, namespace)
		}
		resources = funk.Filter(resources, func(res kube.GenericResource) bool {
			resNS := effectiveNamespace(res.Kind, res.ObjectMeta.GetNamespace())
			return resNS == "" || resNS == namespace
		}).([]kube.GenericResource)
		objects := funk.Map(resources, func(res kube.GenericResource) any {
			return res.Resource.Object
		}).([]any)
		passes, err = check.CheckAdditionalObjects(ctx, groupkind, objects)
		if err != nil {
			return nil, err
		}
	}
	if len(issues) > 0 {
		issueMessages := make([]string, len(issues))
		for i, issue := range issues {
			issueMessages[i] = issue.Message
		}
		logrus.Debugf("there were %d issue(s) validating the schema for test-case %s: %v", len(issueMessages), test.ShortString(), issueMessages)
	} else {
		logrus.Debugf("there were no issues validating the schema for test-case %s", test.ShortString())

	}
	result := makeResult(conf, check, passes, issues)
	if funk.Contains(conf.Mutations, checkID) && len(check.Mutations) > 0 {
		mutations := funk.Map(check.Mutations, func(mutation config.Mutation) config.Mutation {
			mutationCopy := deepCopyMutation(mutation)
			mutationCopy.Path = prefix + mutationCopy.Path
			return mutationCopy
		}).([]config.Mutation)
		result.Mutations = mutations
	}
	return &result, nil
}

// effectiveNamespace is the namespace Kubernetes would use for this object.
// ClusterRole and ClusterRoleBinding are the cluster-scoped kinds this matcher
// looks up or checks; they keep an empty namespace and stay visible everywhere.
// An omitted namespace on any other kind is default, not cluster-wide.
func effectiveNamespace(kind, namespace string) string {
	if namespace != "" {
		return namespace
	}
	switch kind {
	case "ClusterRole", "ClusterRoleBinding":
		return ""
	default:
		return metaV1.NamespaceDefault
	}
}

func getSortedKeys(m map[string]config.Severity) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func deepCopyMutation(source config.Mutation) config.Mutation {
	destination := config.Mutation{
		Op:      source.Op,
		Path:    source.Path,
		Value:   source.Value,
		Comment: source.Comment,
	}
	return destination
}

func getJSONSchemaPrefix(kind string) (prefix string) {
	switch kind {
	case "CronJob":
		prefix = "/spec/jobTemplate/spec/template/spec"
	case "Pod":
		prefix = "/spec"
	case "Deployment", "DaemonSet", "StatefulSet", "Job", "ReplicationController":
		prefix = "/spec/template/spec"
	}
	return prefix
}
