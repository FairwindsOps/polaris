package fix

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/fairwindsops/polaris/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetYamlFiles(t *testing.T) {
	dir := t.TempDir()

	upperYAML := filepath.Join(dir, "upper.YAML")
	mixedYml := filepath.Join(dir, "mixed.Yml")
	ignored := filepath.Join(dir, "notes.txt")
	nestedDir := filepath.Join(dir, "nested.yaml")
	nestedFile := filepath.Join(nestedDir, "lower.yaml")

	require.NoError(t, os.WriteFile(upperYAML, []byte(""), 0o644))
	require.NoError(t, os.WriteFile(mixedYml, []byte(""), 0o644))
	require.NoError(t, os.WriteFile(ignored, []byte(""), 0o644))
	require.NoError(t, os.Mkdir(nestedDir, 0o755))
	require.NoError(t, os.WriteFile(nestedFile, []byte(""), 0o644))

	expected := []string{upperYAML, mixedYml, nestedFile}

	for _, root := range []string{dir, dir + string(os.PathSeparator)} {
		files, err := getYamlFiles(root)
		require.NoError(t, err)
		assert.ElementsMatch(t, expected, files)
	}
}

func TestExecuteDirectoryWithoutTrailingSeparator(t *testing.T) {
	dir := t.TempDir()
	podYAML := `apiVersion: v1
kind: Pod
metadata:
  name: test-pod
spec:
  containers:
  - name: nginx
    image: nginx
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pod.YAML"), []byte(podYAML), 0o644))

	err := Execute(context.Background(), config.Configuration{}, dir, false)
	require.NoError(t, err)
}

func TestExecuteKeepsAllDocuments(t *testing.T) {
	pod := func(name string) string {
		return "apiVersion: v1\nkind: Pod\nmetadata:\n  name: " + name + "\nspec:\n  hostPID: true\n  containers:\n  - name: app\n    image: nginx\n"
	}
	file := filepath.Join(t.TempDir(), "pods.yaml")
	require.NoError(t, os.WriteFile(file, []byte(pod("one")+"--- # second\n"+pod("two")), 0644))

	c, err := config.MergeConfigAndParseFile("", false)
	require.NoError(t, err)
	require.NoError(t, Execute(context.Background(), c, file, false, "hostPIDSet"))

	fixed, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Contains(t, string(fixed), "name: one")
	assert.Contains(t, string(fixed), "name: two")
	assert.NotContains(t, string(fixed), "hostPID: true")
}
