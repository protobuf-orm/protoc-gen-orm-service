package app

import (
	"testing"
	"text/template"

	"github.com/stretchr/testify/require"
)

// A path of a schema file, and of the contract an import names, is separated
// by slashes on every system. Where the system's own separator is one, as on
// the machines this is run on, `path/filepath` passes this too.
func TestContractPath(t *testing.T) {
	for _, tc := range []struct{ namer, src, want string }{
		{"{{ .Name }}_svc.g.proto", "user.proto", "user_svc.g.proto"},
		{"{{ .Name }}_svc.g.proto", "a/b/user.proto", "a/b/user_svc.g.proto"},
		{"{{ .Name }}_svc.g.proto", "a.b/user.v1.proto", "a.b/user.v1_svc.g.proto"},
		{"svc/{{ .Name }}.proto", "a/user.proto", "a/svc/user.proto"},
		{"../svc/{{ .Name }}.proto", "a/user.proto", "svc/user.proto"},
	} {
		t.Run(tc.namer+" of "+tc.src, func(t *testing.T) {
			a, err := New(WithNamer(template.Must(template.New("namer").Parse(tc.namer))))
			require.NoError(t, err)

			path, err := a.contractPath(tc.src)
			require.NoError(t, err)
			require.Equal(t, tc.want, path)
		})
	}
}
