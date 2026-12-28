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

func TestGetYamlFilesSymlink(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pod.yaml"), []byte(""), 0o644))
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(dir, link))

	files, err := getYamlFiles(link)
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(link, "pod.yaml")}, files)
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
