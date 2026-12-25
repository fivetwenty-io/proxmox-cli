package pdm

import (
	"encoding/json"
	"fmt"

	"github.com/fivetwenty-io/proxmox-cli/internal/output"
)

// The two outcomes a certificate probe can report.
const (
	probeTrusted   = "TrustedCertificate"
	probeUntrusted = "UntrustedCertificate"
)

// probeResult renders the outcome of a certificate probe. The server answers
// with the string "TrustedCertificate", or with an object whose only key,
// "UntrustedCertificate", holds the certificate details and fingerprint. The
// table shows a `trusted` field plus those details; structured output is the
// server's answer as it arrived.
func probeResult(data json.RawMessage) (output.Result, error) {
	if len(data) == 0 {
		return output.Result{}, fmt.Errorf("empty response from server")
	}

	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return output.Result{}, fmt.Errorf("decode probe result: %w", err)
	}

	switch v := decoded.(type) {
	case string:
		if v == probeTrusted {
			return output.Result{Single: map[string]string{"trusted": "true"}, Raw: decoded}, nil
		}
	case map[string]any:
		if info, ok := v[probeUntrusted].(map[string]any); ok {
			single := stringMap(info)
			single["trusted"] = "false"

			return output.Result{Single: single, Raw: decoded}, nil
		}
	}

	return output.Result{}, fmt.Errorf("unexpected probe response: %s", data)
}
