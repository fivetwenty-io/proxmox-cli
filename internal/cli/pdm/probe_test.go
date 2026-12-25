package pdm

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

// TestProbes_PrintOutcome drives the three certificate probes against a
// trusted answer, an untrusted answer, and an empty one.
func TestProbes_PrintOutcome(t *testing.T) {
	probes := []struct {
		name, pattern string
		cmd           func() *cobra.Command
		args          []string
		form          map[string]string
	}{
		{
			name: "pbs", pattern: "POST /api2/json/pbs/probe-tls", cmd: newPbsProbeTLSCmd,
			args: []string{"probe-tls", "--hostname", "10.0.0.5"},
			form: map[string]string{"hostname": "10.0.0.5"},
		},
		{
			name: "pve", pattern: "POST /api2/json/pve/probe-tls", cmd: newPveProbeTLSCmd,
			args: []string{"probe-tls", "--hostname", "10.0.0.5", "--fingerprint", "aa:bb"},
			form: map[string]string{"hostname": "10.0.0.5", "fingerprint": "aa:bb"},
		},
		{
			name: "remote", pattern: "POST /api2/json/remotes/remote/alpha/probe-certificate",
			cmd:  newRemoteProbeCertificateCmd,
			args: []string{"probe-certificate", "alpha", "--node", "10.0.0.1"},
			form: map[string]string{"node": "10.0.0.1"},
		},
	}
	untrusted := map[string]any{"UntrustedCertificate": map[string]any{
		"fingerprint": "de:ad:be:ef", "subject": "CN=pve1", "not-after": 1900000000,
	}}

	for _, p := range probes {
		t.Run(p.name, func(t *testing.T) {
			do := func(format output.Format, payload any) (string, recordedRequest, error) {
				f, pc := newFakeClient(t)
				var rec recordedRequest
				recordJSON(f, p.pattern, &rec, payload)

				var buf bytes.Buffer
				err := run(depsFor(t, pc, format, false), &buf, p.cmd(), p.args...)

				return buf.String(), rec, err
			}

			out, rec, err := do(output.FormatTable, "TrustedCertificate")
			require.NoError(t, err)
			require.Contains(t, out, "trusted")
			require.Contains(t, out, "true")
			require.Len(t, rec.form, len(p.form))
			for k, v := range p.form {
				require.Equal(t, v, rec.form.Get(k))
			}

			out, _, err = do(output.FormatTable, untrusted)
			require.NoError(t, err)
			require.Contains(t, out, "false")
			require.Contains(t, out, "de:ad:be:ef")
			require.Contains(t, out, "CN=pve1")
			require.Contains(t, out, "1900000000")

			out, _, err = do(output.FormatJSON, untrusted)
			require.NoError(t, err)
			require.Contains(t, out, `"UntrustedCertificate"`)

			_, _, err = do(output.FormatTable, nil)
			require.ErrorContains(t, err, "empty response")

			_, _, err = do(output.FormatTable, "Nonsense")
			require.ErrorContains(t, err, "unexpected probe response")
		})
	}
}
