// Copyright 2019 FairwindsOps Inc
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package validator

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	conf "github.com/fairwindsops/polaris/pkg/config"
	"github.com/fairwindsops/polaris/pkg/kube"
	"github.com/fairwindsops/polaris/test"
)

func TestGenerateNameManifestIsAudited(t *testing.T) {
	c := conf.Configuration{
		Checks: map[string]conf.Severity{
			"hostNetworkSet": conf.SeverityDanger,
		},
	}

	pod := test.MockPod()
	pod.Name = ""
	pod.GenerateName = "privileged-job-"
	pod.Spec.HostNetwork = true
	resource, err := kube.NewGenericResourceFromPod(pod, nil)
	require.NoError(t, err)

	results, err := ApplyAllSchemaChecksToAllResources(context.Background(), &c, nil, []kube.GenericResource{resource})
	require.NoError(t, err)
	require.Len(t, results, 1, "a manifest with metadata.generateName and no metadata.name should still be audited")
	assert.Equal(t, "privileged-job-", results[0].Name)
	assert.False(t, results[0].PodResult.Results["hostNetworkSet"].Success)
}

func TestNamedManifestKeepsItsName(t *testing.T) {
	c := conf.Configuration{
		Checks: map[string]conf.Severity{
			"hostNetworkSet": conf.SeverityDanger,
		},
	}

	pod := test.MockPod()
	pod.GenerateName = "ignored-"
	resource, err := kube.NewGenericResourceFromPod(pod, nil)
	require.NoError(t, err)

	results, err := ApplyAllSchemaChecksToAllResources(context.Background(), &c, nil, []kube.GenericResource{resource})
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, "test", results[0].Name)
}

func TestUnnamedManifestWithoutGenerateNameIsSkipped(t *testing.T) {
	c := conf.Configuration{
		Checks: map[string]conf.Severity{
			"hostNetworkSet": conf.SeverityDanger,
		},
	}

	pod := corev1.Pod{Spec: test.MockPod().Spec}
	resource, err := kube.NewGenericResourceFromPod(pod, nil)
	require.NoError(t, err)

	results, err := ApplyAllSchemaChecksToAllResources(context.Background(), &c, nil, []kube.GenericResource{resource})
	require.NoError(t, err)
	assert.Empty(t, results)
}
