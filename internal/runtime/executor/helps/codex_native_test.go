package helps

import (
	"net/http"
	"reflect"
	"testing"
)

func TestAlignCodexCLIOriginator(t *testing.T) {
	const tuiUA = "codex-tui/0.177.3 (Linux; x86_64) codex-tui-terminal (codex-tui; 0.177.3)"
	const execUA = "codex_exec/0.177.3 (Linux; x86_64) codex-tui-terminal (codex_exec; 0.177.3)"
	body := func(mode string) []byte {
		return []byte(`{"client_metadata":{"originator":"` + mode + `"}}`)
	}
	for _, tc := range []struct{ from, to, account, want string }{
		{"codex-tui", "codex_exec", tuiUA, execUA},
		{"codex_exec", "codex-tui", execUA, tuiUA},
		{"codex-tui", "codex_exec", "codex-tui/0.177.3", "codex_exec/0.177.3"},
	} {
		headers := http.Header{"User-Agent": {tc.account}, "Originator": {tc.from}}
		client := http.Header{"User-Agent": {tc.to + "/0.179.0"}, "Originator": {tc.to}}
		AlignCodexCLIOriginator(headers, client, body(tc.to), body(tc.to))
		if headers.Get("User-Agent") != tc.want || headers.Get("Originator") != tc.to {
			t.Fatalf("%s to %s: got %v", tc.from, tc.to, headers)
		}
	}
}

func TestCodexCLIOriginatorGuardrails(t *testing.T) {
	const execBody = `{"client_metadata":{"originator":"codex_exec"}}`
	const tuiBody = `{"client_metadata":{"originator":"codex-tui"}}`
	for _, tc := range []struct {
		name            string
		change          func(out, in http.Header)
		original, final string
	}{
		{"desktop", func(_, in http.Header) { in.Set("User-Agent", "Codex Desktop/1.2.3") }, execBody, execBody},
		{"other product", func(_, in http.Header) { in.Set("User-Agent", "codex_exec_extra/1.0") }, execBody, execBody},
		{"comment disagrees", func(_, in http.Header) { in.Set("User-Agent", "codex_exec/1.0 (Codex Desktop; 1.0)") }, execBody, execBody},
		{"unknown mode", func(_, in http.Header) { in.Set("Originator", "codex_vscode") }, execBody, execBody},
		{"no originator", func(_, in http.Header) { in.Del("Originator") }, execBody, execBody},
		{"no UA", func(_, in http.Header) { in.Del("User-Agent") }, execBody, execBody},
		{"duplicate UA", func(_, in http.Header) { in.Add("User-Agent", "other/1.0") }, execBody, execBody},
		{"duplicate originator", func(_, in http.Header) { in.Add("Originator", "codex-tui") }, execBody, execBody},
		{"account UA", func(out, _ http.Header) { out.Set("User-Agent", "custom/2.0") }, execBody, execBody},
		{"account originator", func(out, _ http.Header) { out.Set("Originator", "custom") }, execBody, execBody},
		{"legacy", nil, "{}", "{}"},
		{"body disagrees", nil, tuiBody, tuiBody},
		{"injected by rule", nil, "{}", execBody},
		{"overridden by rule", nil, execBody, tuiBody},
		{"filtered by rule", nil, execBody, "{}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := http.Header{"User-Agent": {"codex-tui/0.177.3"}, "Originator": {"codex-tui"}}
			in := http.Header{"User-Agent": {"codex_exec/0.179.0"}, "Originator": {"codex_exec"}}
			if tc.change != nil {
				tc.change(out, in)
			}
			before := out.Clone()
			AlignCodexCLIOriginator(out, in, []byte(tc.original), []byte(tc.final))
			if !reflect.DeepEqual(out, before) {
				t.Fatalf("unexpected header change: %v -> %v", before, out)
			}
		})
	}
}
