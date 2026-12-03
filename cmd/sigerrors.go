package cmd

import (
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/luizeduardocarvalho/genomehub/internal/sign"
)

// Signature failures are where users get stuck after a key rotation, so the
// errors below say which key was trusted and where it came from, which key the
// mirror says it signs with, and what to do next.

const trustBuiltin = "builtin"

// verifyKeySource names where resolveNetwork took the trusted key from (same
// precedence: flag, env, config file, built-in default).
func verifyKeySource(flagVerifyKey string) string {
	switch {
	case strings.TrimSpace(flagVerifyKey) != "":
		return "--verify-key"
	case strings.TrimSpace(os.Getenv("GENOMEHUB_VERIFY_KEY")) != "":
		return "GENOMEHUB_VERIFY_KEY"
	case strings.TrimSpace(loadCLIConfig().VerifyKey) != "":
		return "verify-key in " + configPath()
	default:
		return trustBuiltin
	}
}

// dropPinHint says how to stop overriding the built-in key for each source.
func dropPinHint(source string) string {
	switch {
	case source == "--verify-key":
		return "drop --verify-key"
	case source == "GENOMEHUB_VERIFY_KEY":
		return "unset GENOMEHUB_VERIFY_KEY"
	case strings.HasPrefix(source, "verify-key in "):
		return "run `genomehub config unset verify-key`"
	default:
		return "remove it"
	}
}

func shortKey(k string) string {
	if len(k) > 12 {
		return k[:12] + "…"
	}
	return k
}

func shortKeys(keys []string) string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = shortKey(k)
	}
	return strings.Join(out, ", ")
}

// unsignedError explains a missing detached signature (kind is "manifest" or
// "delta", sigPath the URL path that was requested).
func (d *downloader) unsignedError(kind, assembly, sigPath string, status int) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s is not signed: %s%s returned HTTP %d, so it cannot be verified.\n", kind, assembly, d.server, sigPath, status)
	if status >= 500 || status == http.StatusTooManyRequests {
		b.WriteString("  The mirror may be overloaded or down; retry in a moment.\n")
	}
	b.WriteString("  If you trust this mirror, re-run with --no-verify (every segment is still checked against its hash).\n")
	b.WriteString("  If you run this mirror, publish signatures: genomehub mirror --sign-key <key> (see docs/deploy-mirror.md).")
	return fmt.Errorf("%s", b.String())
}

// untrustedError explains a signature that no trusted key verifies.
func (d *downloader) untrustedError(kind, assembly string) error {
	trusted := d.verifyKeys()
	source := d.trustSource
	if source == "" {
		source = "your configuration"
	}

	// The mirror's advertised key is not evidence of anything (whoever serves
	// a forged manifest can serve a matching pubkey), but it tells a rotated
	// key apart from tampering in the common, honest case.
	var mirrorKey string
	if body, status, err := d.get("/pubkey"); err == nil && status == http.StatusOK {
		if keys, err := sign.ResolvePublicKeys(strings.TrimSpace(string(body))); err == nil && len(keys) == 1 {
			mirrorKey = keys[0]
		}
	}
	mirrorTrusted := false
	for _, k := range trusted {
		if k == mirrorKey {
			mirrorTrusted = true
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%s %s is signed by a key this genomehub does not trust.\n", kind, assembly)
	if source == trustBuiltin {
		fmt.Fprintf(&b, "  trusted: %s (built into genomehub %s)\n", shortKeys(trusted), resolvedVersion())
	} else {
		fmt.Fprintf(&b, "  trusted: %s (from %s)\n", shortKeys(trusted), source)
	}
	if mirrorKey != "" {
		fmt.Fprintf(&b, "  mirror:  %s (advertised at %s/pubkey)\n", shortKey(mirrorKey), d.server)
	}

	switch {
	case mirrorTrusted:
		// The mirror claims a key we trust, yet the bytes do not verify.
		b.WriteString("  The mirror signs with a trusted key, but this signature does not match: the file was altered\n")
		b.WriteString("  in transit, by a peer, or on the mirror. Do not bypass this with --no-verify; retry with\n")
		b.WriteString("  --tracker none to read straight from the mirror, and report it if it persists.")
	case source == trustBuiltin:
		fmt.Fprintf(&b, "  The mirror probably rotated its signing key after this release. Update genomehub and retry:\n    %s\n", upgradeCommand())
		b.WriteString("  If the latest release fails too, do not use --no-verify: the file may have been tampered with.")
	default:
		b.WriteString("  That setting overrides genomehub's built-in key. If the mirror rotated its key, set the new\n")
		fmt.Fprintf(&b, "  key from its operator there, or %s to use the built-in key.\n", dropPinHint(source))
		b.WriteString("  Otherwise do not use --no-verify: the file may have been tampered with.")
	}
	return fmt.Errorf("%s", b.String())
}
