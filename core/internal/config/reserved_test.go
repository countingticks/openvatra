package config

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// helpFlags reads llama-server --help: a flag line starts with "-"; the tokens ending in "," are names, the first
// token without one is the last name, and a placeholder is the token after it when one space separates them.
func helpFlags(help string) map[string]string {
	flags := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(help, "\r", ""), "\n") {
		if !strings.HasPrefix(line, "-") {
			continue
		}
		type token struct{ text, gap string }
		var tokens []token
		for rest := line; rest != ""; {
			end := strings.IndexAny(rest, " \t")
			if end < 0 {
				tokens = append(tokens, token{rest, ""})
				break
			}
			gapEnd := end
			for gapEnd < len(rest) && (rest[gapEnd] == ' ' || rest[gapEnd] == '\t') {
				gapEnd++
			}
			tokens = append(tokens, token{rest[:end], rest[end:gapEnd]})
			rest = rest[gapEnd:]
		}
		var names []string
		placeholder := ""
		for i, tok := range tokens {
			if name, ok := strings.CutSuffix(tok.text, ","); ok {
				names = append(names, name)
				continue
			}
			names = append(names, tok.text)
			if tok.gap == " " && i+1 < len(tokens) {
				placeholder = tokens[i+1].text
			}
			break
		}
		for _, name := range names {
			flags[name] = placeholder
		}
	}
	return flags
}

func TestHelpFlagsParser(t *testing.T) {
	for _, c := range []struct {
		line        string
		names       []string
		placeholder string
	}{
		{"-hf,   -hfr, --hf-repo <user>/<model>[:quant]", []string{"-hf", "-hfr", "--hf-repo"}, "<user>/<model>[:quant]"},
		{"--metrics                               enable …", []string{"--metrics"}, ""},
		{"--ui-config-file, --webui-config-file PATH", []string{"--ui-config-file", "--webui-config-file"}, "PATH"},
	} {
		got := helpFlags(c.line)
		if len(got) != len(c.names) {
			t.Fatalf("%q: names = %v, want %v", c.line, got, c.names)
		}
		for _, name := range c.names {
			if p, ok := got[name]; !ok || p != c.placeholder {
				t.Fatalf("%q: %s = %q (%v), want %q", c.line, name, p, ok, c.placeholder)
			}
		}
	}
}

func TestReservedFlagsMatchFixture(t *testing.T) {
	data, err := os.ReadFile("testdata/reserved.json")
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ReservedFlags, want) {
		t.Fatalf("ReservedFlags differs from testdata/reserved.json (src/shared/args.ts is tested against the same file)")
	}
	seen := map[string]bool{}
	for _, name := range ReservedFlags {
		if seen[name] {
			t.Errorf("%s is listed twice", name)
		}
		seen[name] = true
	}
}

func pinnedHelp(t *testing.T) map[string]string {
	t.Helper()
	data, err := os.ReadFile("../../../resources/llama/llama.json")
	if err != nil {
		t.Fatal(err)
	}
	var pin struct {
		Tag string `json:"tag"`
	}
	if err := json.Unmarshal(data, &pin); err != nil {
		t.Fatal(err)
	}
	help, err := os.ReadFile("testdata/llama-server-help-" + pin.Tag + ".txt")
	if err != nil {
		t.Fatalf("pin bumped: save `llama-server --help` of %s as testdata/llama-server-help-%s.txt and remove the old one", pin.Tag, pin.Tag)
	}
	return helpFlags(string(help))
}

func TestReservedFlagsExistInPinnedHelp(t *testing.T) {
	help := pinnedHelp(t)
	for _, name := range ReservedFlags {
		if _, ok := help[name]; !ok {
			t.Errorf("%s is not in the pinned llama-server --help (typo, or the pin removed it)", name)
		}
	}
}

func TestPinnedHelpFlagsThatTakeFilesOrAddressesAreReserved(t *testing.T) {
	// A flag whose placeholder says FNAME but is not a file goes here with the reason.
	allowed := map[string]string{"--tts-lang": "takes a language code"}
	risky := regexp.MustCompile(`FNAME|FILE|PATH|DIR|URL|SERVERS|HOST|PORT|<user>|<repo>`)
	var missing []string
	for name, placeholder := range pinnedHelp(t) {
		if risky.MatchString(placeholder) && !slices.Contains(ReservedFlags, name) {
			if _, ok := allowed[name]; !ok {
				missing = append(missing, name)
			}
		}
	}
	slices.Sort(missing)
	if len(missing) > 0 {
		t.Fatalf("flags that read files or open addresses are not reserved: %s; reserve each in ReservedFlags (and src/shared/args.ts) or add it to allowed with the reason",
			strings.Join(missing, ", "))
	}
}
