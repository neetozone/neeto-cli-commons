package render

import (
	"strings"
	"testing"

	"github.com/neetozone/neeto-cli-commons/v2/config"
)

func TestCommonsAssetURL_RefKinds(t *testing.T) {
	cases := map[string]string{
		"":              "main",
		"main":          "main",
		"1.2.0":         "v1.2.0",
		"v1.2.0":        "v1.2.0",
		"topic/scripts": "topic%2Fscripts",
	}
	for in, want := range cases {
		got := commonsAssetURL(config.Product{CommonsVersion: in}, releaseScriptAsset)
		if !strings.HasSuffix(got, "?ref="+want) {
			t.Errorf("CommonsVersion %q -> %q, want it to end in ?ref=%s", in, got, want)
		}
	}
}
