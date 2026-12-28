package render_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var releaseStubs = map[string]string{
	"git": `echo "git $*" >> "$CALLS"
case "$1 $2" in
  "log -1") echo "Add a command" ;;
  "tag --list") echo v1.0.0 ;;
  "ls-remote "*) exit 2 ;;
esac`,
	"gh": `case "$1 $2" in
  "pr list") echo 7 ;;
  "pr view") echo patch ;;
  "api -X")
    echo "gh $GH_TOKEN $*" >> "$CALLS"
    [[ "$*" == *"sha=sha-1 "* ]] ;;
  "api "*) echo "sha-$(grep -c "api -X PUT" "$CALLS")" ;;
esac`,
	"go": `case "$*" in
  *--env*) printf '%s\n' REPO_NAME=neeto-cal-cli TAP_OWNER=neetozone TAP_REPO=homebrew-tap PRETTY_NAME=NeetoCal BINARY_NAME=neetocal ;;
esac`,
	"goreleaser": `echo "goreleaser $*" >> "$CALLS"
mkdir -p dist/homebrew/Formula
echo formula > dist/homebrew/Formula/neetocal.rb`,
	"sleep": "",
	"curl": `case "$*" in
  *access_tokens*homebrew-tap*) echo '{"token":"tap-write"}' ;;
  *access_tokens*'"contents":"write"'*) echo '{"token":"product-write"}' ;;
  *access_tokens*) echo '{"token":"product-read"}' ;;
  *"Bearer $REJECTED_TOKEN"*) printf 'HTTP/2 401 \r\n\r\n{"message":"Bad credentials"}' ;;
  *) printf 'HTTP/2 200 \r\n\r\n{"resources":{"core":{"remaining":9,"limit":9},"graphql":{"remaining":9,"limit":9}}}' ;;
esac`,
	"aws":       "",
	"sha256sum": "",
}

func TestReleaseScriptTagsOnlyWithAcceptedTokens(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	privateKey := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	script, err := filepath.Abs("../assets/release.sh")
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, appID, rejected, output string
		released                      bool
	}{
		{name: "accepted tokens", appID: "1", rejected: "none", output: "Pushed tag v1.0.1", released: true},
		{name: "rejected product token", appID: "1", rejected: "product-write", output: "Token rejected by GitHub"},
		{name: "rejected tap token", appID: "1", rejected: "tap-write", output: "Token rejected by GitHub"},
		{name: "missing app id", rejected: "none", output: "GITHUB_BOT_APP_ID is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, body := range releaseStubs {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/bash\n"+body+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			calls := filepath.Join(dir, "calls")
			for path, body := range map[string]string{calls: "", filepath.Join(dir, ".neeto-cli.yml"): "", filepath.Join(dir, "VERSION"): "1.0.0\n"} {
				if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			for _, tool := range []string{"jq", "openssl"} {
				path, err := exec.LookPath(tool)
				if err != nil {
					t.Fatalf("the token script needs %s: %v", tool, err)
				}
				if err := os.Symlink(path, filepath.Join(dir, tool)); err != nil {
					t.Fatal(err)
				}
			}

			cmd := exec.Command("/bin/bash", script)
			cmd.Dir = dir
			cmd.Env = []string{
				"PATH=" + dir + ":/usr/bin:/bin",
				"HOME=" + dir, "CALLS=" + calls, "AWS_REGION=us-east-1", "GITHUB_ACCESS_TOKEN=unused",
				"GITHUB_BOT_APP_ID=" + tc.appID, "GITHUB_BOT_INSTALLATION_ID=1", "GITHUB_BOT_PRIVATE_KEY=" + privateKey,
				"REJECTED_TOKEN=" + tc.rejected,
			}
			// The goreleaser stub builds no archives, so even an accepted run stops before the uploads.
			output, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("release.sh succeeded:\n%s", output)
			}
			if !strings.Contains(string(output), tc.output) {
				t.Errorf("output does not contain %q:\n%s", tc.output, output)
			}
			log, err := os.ReadFile(calls)
			if err != nil {
				t.Fatal(err)
			}
			for _, call := range []string{"git push origin v1.0.1", "goreleaser release"} {
				if got := strings.Contains(string(log), call); got != tc.released {
					t.Errorf("ran %q = %t, want %t:\n%s", call, got, tc.released, log)
				}
			}
			// The gh stub refuses the first update and then wants the new sha, as GitHub does when another release pushes first.
			wantUpdates := 0
			if tc.released {
				wantUpdates = 2
			}
			update := "gh tap-write api -X PUT repos/neetozone/homebrew-tap/contents/Formula/neetocal.rb"
			if got := strings.Count(string(log), update); got != wantUpdates {
				t.Errorf("formula updates = %d, want %d:\n%s", got, wantUpdates, log)
			}
			if got := strings.Contains(string(output), "Updated the Homebrew formula."); got != tc.released {
				t.Errorf("formula updated = %t, want %t:\n%s", got, tc.released, output)
			}
		})
	}
}
