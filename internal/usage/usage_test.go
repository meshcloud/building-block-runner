package usage

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_WriteFileAndParse_RoundTrip(t *testing.T) {
	record := Record{
		Mode:         "apply",
		PreRunScript: true,
		Backend:      BackendMeshStack,
		Providers:    map[string]string{"hashicorp/external": "2.3.5"},
		State:        &State{Bytes: 180, Resources: 1, MainProvider: "hashicorp/external"},
	}
	path := filepath.Join(t.TempDir(), "termination-log")

	require.NoError(t, record.WriteFile(path))

	written, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.JSONEq(t, `{"mode":"apply","preRunScript":true,"workspace":false,"backend":"meshstack",`+
		`"providers":{"hashicorp/external":"2.3.5"},"state":{"bytes":180,"resources":1,"mainProvider":"hashicorp/external"}}`, string(written))
	parsed, err := Parse(string(written))
	require.NoError(t, err)
	assert.Equal(t, record, parsed)
}

func Test_Encode_TooManyProviders_DropsTheLastUntilItFits(t *testing.T) {
	providers := map[string]string{}
	for i := range 200 {
		providers[fmt.Sprintf("example/provider-%03d", i)] = "1.0.0"
	}
	record := Record{Mode: "apply", Backend: BackendNone, Providers: providers}

	encoded, err := record.Encode()

	require.NoError(t, err)
	assert.LessOrEqual(t, len(encoded), MaxBytes)
	assert.Len(t, providers, 200, "the record keeps its providers")
	parsed, err := Parse(string(encoded))
	require.NoError(t, err)
	assert.True(t, parsed.Truncated)
	assert.Contains(t, parsed.Providers, "example/provider-000")
	assert.NotContains(t, parsed.Providers, "example/provider-199")
}

func Test_Parse_RejectsAMessageThatIsNoRecord(t *testing.T) {
	for _, message := range []string{"", "Error: the pod was OOMKilled", `{"backend":"s3"}`} {
		_, err := Parse(message)
		assert.Error(t, err, message)
	}
}

func Test_ProviderName_DropsOnlyTheDefaultRegistries(t *testing.T) {
	assert.Equal(t, "hashicorp/aws", ProviderName("registry.opentofu.org/hashicorp/aws"))
	assert.Equal(t, "hashicorp/aws", ProviderName("registry.terraform.io/hashicorp/aws"))
	assert.Equal(t, "example.com/acme/custom", ProviderName("example.com/acme/custom"))
}

func Test_Encode_TooManyTools_DropsTheLastToolsFirst(t *testing.T) {
	tools := make([]Tool, 0, 200)
	for i := range 200 {
		tools = append(tools, Tool{Name: fmt.Sprintf("tool-%03d", i), Source: ToolSourceProfile})
	}
	record := Record{Mode: "apply", Backend: BackendNone, Providers: map[string]string{"hashicorp/aws": "6.0.0"}, Tools: tools}

	encoded, err := record.Encode()

	require.NoError(t, err)
	assert.LessOrEqual(t, len(encoded), MaxBytes)
	parsed, err := Parse(string(encoded))
	require.NoError(t, err)
	assert.True(t, parsed.Truncated)
	assert.Equal(t, record.Providers, parsed.Providers)
	assert.Equal(t, tools[:len(parsed.Tools)], parsed.Tools)
}
