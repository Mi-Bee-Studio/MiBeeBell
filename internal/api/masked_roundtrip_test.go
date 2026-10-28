package api

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMergeMaskedConfig pins the keep-if-masked PUT semantics: a value equal
// to the read-side mask sentinel means "unchanged" and must be substituted
// with the stored value, anything else passes through verbatim.
func TestMergeMaskedConfig(t *testing.T) {
	stored := `{"url":"http://real.example/hook","secret":"s3cr3t","note":"visible"}`

	// untouched round-trip of a masked read: both masked keys restored
	in := `{"url":"***","secret":"***","note":"visible"}`
	out := mergeMaskedConfig(stored, in)
	var m map[string]string
	require.NoError(t, jsonUnmarshal(out, &m))
	assert.Equal(t, "http://real.example/hook", m["url"])
	assert.Equal(t, "s3cr3t", m["secret"])
	assert.Equal(t, "visible", m["note"])

	// explicit overwrite wins over the stored value
	out = mergeMaskedConfig(stored, `{"url":"http://new.example/hook"}`)
	require.NoError(t, jsonUnmarshal(out, &m))
	assert.Equal(t, "http://new.example/hook", m["url"])

	// no masked values: incoming returned untouched (byte-identical)
	unchanged := `{"url":"http://x.example/"}`
	assert.Equal(t, unchanged, mergeMaskedConfig(stored, unchanged))

	// masked key absent from stored config: nothing to restore, stays as sent
	out = mergeMaskedConfig(stored, `{"token":"***"}`)
	require.NoError(t, jsonUnmarshal(out, &m))
	assert.Equal(t, "***", m["token"])

	// malformed or non-object shapes pass through unchanged
	assert.Equal(t, "not json", mergeMaskedConfig(stored, "not json"))
	assert.Equal(t, "{}", mergeMaskedConfig("", "{}"), "empty stored config: incoming passes through")
}

// jsonUnmarshal is a tiny helper to keep the assertions readable.
func jsonUnmarshal(s string, v any) error {
	return json.Unmarshal([]byte(s), v)
}
