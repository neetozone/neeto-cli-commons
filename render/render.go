package render

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"text/template"

	"github.com/neetozone/neeto-cli-commons/v2/assets"
	"github.com/neetozone/neeto-cli-commons/v2/config"
	"github.com/neetozone/neeto-cli-commons/v2/plugin"
)

const markerPrefix = "neeto-cli-commons:"

const (
	releaseScriptAsset = "release.sh"
	mintScriptAsset    = "mint_github_app_token.sh"
)

type target struct {
	asset string
	dest  string
}

var repoFiles = []target{
	{"goreleaser.yml", ".goreleaser.yml"},
	{"gitignore", ".gitignore"},
	{"golangci.yml", ".golangci.yml"},
	{"makefile", "Makefile"},
	{"mise.toml", "mise.toml"},
	{"bin-setup", "bin/setup"},
	{"githooks/pre-commit", ".githooks/pre-commit"},
	{"neetoci/verify.yml", ".neetoci/verify.yml"},
	{"neetoci/release.yml", ".neetoci/release.yml"},
	{"installers/install.sh", "installers/install.sh"},
	{"installers/install.ps1", "installers/install.ps1"},
	{"installers/install.cmd", "installers/install.cmd"},
	{"commands/doctor.md", "commands/doctor.md"},
	{"docs/adding-commands.md", "docs/adding-commands.md"},
	{"docs/api-wrapper-reference.md", "docs/api-wrapper-reference.md"},
}

func All(p config.Product) (map[string][]byte, error) {
	out := make(map[string][]byte, len(repoFiles))
	for _, t := range repoFiles {
		data, err := File(p, t.asset)
		if err != nil {
			return nil, err
		}
		out[t.dest] = data
	}

	pl := plugin.New(p)
	pluginJSON, err := pl.PluginJSON()
	if err != nil {
		return nil, err
	}
	marketplaceJSON, err := pl.MarketplaceJSON()
	if err != nil {
		return nil, err
	}
	hooksJSON, err := pl.HooksJSON()
	if err != nil {
		return nil, err
	}
	out[".claude-plugin/plugin.json"] = pluginJSON
	out[".claude-plugin/marketplace.json"] = marketplaceJSON
	out["hooks/hooks.json"] = hooksJSON
	out["hooks/session-start.sh"] = []byte(pl.SessionStartScript())

	return out, nil
}

func File(p config.Product, name string) ([]byte, error) {
	if name == releaseScriptAsset || name == mintScriptAsset {
		return fs.ReadFile(assets.FS, name)
	}

	raw, err := fs.ReadFile(assets.FS, name+".tmpl")
	if err != nil {
		return nil, fmt.Errorf("Unknown asset %q: %w", name, err)
	}

	tmpl, err := template.New(name).Funcs(funcs()).Option("missingkey=error").Parse(string(raw))
	if err != nil {
		return nil, fmt.Errorf("Could not parse asset %q: %w", name, err)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, p); err != nil {
		return nil, fmt.Errorf("Could not render asset %q: %w", name, err)
	}
	return buf.Bytes(), nil
}

func Names() []string {
	var names []string
	err := fs.WalkDir(assets.FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if strings.HasSuffix(p, ".tmpl") {
			names = append(names, strings.TrimSuffix(p, ".tmpl"))
		}
		return nil
	})
	if err != nil {
		return nil
	}
	names = append(names, releaseScriptAsset, mintScriptAsset)
	sort.Strings(names)
	return names
}

func SectionNames() []string {
	return []string{
		"installation",
		"verify-installation",
		"prerequisites",
		"make-targets",
		"global-flags",
		"release",
		"ai-coding-assistants",
	}
}

func MergeREADME(p config.Product, existing []byte) ([]byte, error) {
	out := existing
	for _, name := range SectionNames() {
		block, err := File(p, "readme-sections/"+name)
		if err != nil {
			return nil, err
		}
		start, end := markers(name)
		i := bytes.Index(out, start)
		if i < 0 {
			continue
		}
		j := bytes.Index(out[i:], end)
		if j < 0 {
			return nil, fmt.Errorf("README section %q has a start marker but no end marker", name)
		}
		j += i + len(end)

		merged := make([]byte, 0, len(out)+len(block))
		merged = append(merged, out[:i]...)
		merged = append(merged, bytes.TrimRight(block, "\n")...)
		merged = append(merged, out[j:]...)
		out = merged
	}
	return out, nil
}

func MissingSections(existing []byte) []string {
	var missing []string
	for _, name := range SectionNames() {
		start, _ := markers(name)
		if !bytes.Contains(existing, start) {
			missing = append(missing, name)
		}
	}
	return missing
}

func ReleaseScript() []byte {
	return script(releaseScriptAsset)
}

func script(name string) []byte {
	data, err := fs.ReadFile(assets.FS, name)
	if err != nil {
		panic(err)
	}
	return data
}

func ReleaseScriptSHA256() string {
	return scriptSHA256(releaseScriptAsset)
}

func scriptSHA256(name string) string {
	sum := sha256.Sum256(script(name))
	return hex.EncodeToString(sum[:])
}

func IsExecutable(repoPath string) bool {
	switch repoPath {
	case "bin/setup", ".githooks/pre-commit":
		return true
	}
	return strings.HasSuffix(repoPath, ".sh")
}

func ShellEnv(p config.Product) string {
	tapOwner, tapRepo := splitTap(p.HomebrewTap)
	pairs := [][2]string{
		{"BINARY_NAME", p.BinaryName},
		{"REPO_NAME", p.RepoName},
		{"TAP_OWNER", tapOwner},
		{"TAP_REPO", tapRepo},
		{"PRETTY_NAME", p.PrettyName},
		{"S3_BUCKET", p.S3Bucket},
		{"S3_PREFIX", p.S3PathPrefix},
		{"S3_BASE", "s3://" + p.S3Bucket + "/" + p.S3PathPrefix},
		{"S3_HTTPS_BASE", p.S3URLBase()},
	}
	var b strings.Builder
	for _, kv := range pairs {
		fmt.Fprintf(&b, "%s=%s\n", kv[0], shellQuote(kv[1]))
	}
	return b.String()
}

func markers(name string) (start, end []byte) {
	return []byte("<!-- " + markerPrefix + name + ":start -->"),
		[]byte("<!-- " + markerPrefix + name + ":end -->")
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func funcs() template.FuncMap {
	return template.FuncMap{
		"tapOwner": func(p config.Product) string {
			owner, _ := splitTap(p.HomebrewTap)
			return owner
		},
		"tapRepo": func(p config.Product) string {
			_, repo := splitTap(p.HomebrewTap)
			return repo
		},
		"commonsAssetURL":  commonsAssetURL,
		"releaseScriptSHA": ReleaseScriptSHA256,
		"mintScriptSHA":    func() string { return scriptSHA256(mintScriptAsset) },
	}
}

func splitTap(tap string) (owner, repo string) {
	owner, repo, found := strings.Cut(tap, "/")
	if !found || repo == "" {
		return owner, "homebrew-tap"
	}
	if !strings.HasPrefix(repo, "homebrew-") {
		repo = "homebrew-" + repo
	}
	return owner, repo
}

var bareSemver = regexp.MustCompile(`^\d+\.\d+`)

func commonsAssetURL(p config.Product, asset string) string {
	ref := p.CommonsVersion
	switch {
	case ref == "":
		ref = "main"
	case bareSemver.MatchString(ref):
		ref = "v" + ref
	}
	return "https://api.github.com/repos/neetozone/neeto-cli-commons/contents/assets/" + asset + "?ref=" + url.QueryEscape(ref)
}
