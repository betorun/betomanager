package openai

import (
	"encoding/json"
	"strings"
	"testing"
)

// Cas relevés à l'audit : morceaux sans index, id absent, index clairsemés,
// extra_content null. Chaque appel doit garder son nom et ses arguments.
func TestAccumulatorToolCallSplitting(t *testing.T) {
	cases := []struct {
		name   string
		chunks []string // tableaux delta.tool_calls, un par morceau
		want   string   // appels « id|nom|arguments » séparés par « ; »
	}{
		{"deux appels sans index ni id dans un morceau",
			[]string{`[{"function":{"name":"a","arguments":"{}"}},{"function":{"name":"b","arguments":"{}"}}]`},
			"call_0|a|{};call_1|b|{}"},
		{"appel avec id puis appel sans id dans un morceau",
			[]string{`[{"id":"x","function":{"name":"a","arguments":"{}"}},{"function":{"name":"b","arguments":""}}]`},
			"x|a|{};call_1|b|"},
		{"appels sans id dans des morceaux séparés",
			[]string{`[{"function":{"name":"a","arguments":"{}"}}]`, `[{"function":{"name":"b","arguments":"{}"}}]`},
			"call_0|a|{};call_1|b|{}"},
		{"fragments d'arguments sans index ni id",
			[]string{`[{"id":"x","function":{"name":"a","arguments":"{\"k\":"}}]`, `[{"function":{"arguments":"1}"}}]`},
			`x|a|{"k":1}`},
		{"index clairsemé puis appel sans index",
			[]string{`[{"index":1,"id":"x","function":{"name":"a","arguments":"{}"}}]`, `[{"id":"y","function":{"name":"b","arguments":"{}"}}]`},
			"x|a|{};y|b|{}"},
		{"format OpenAI classique",
			[]string{`[{"index":0,"id":"x","function":{"name":"a","arguments":""}}]`, `[{"index":0,"function":{"arguments":"{}"}}]`,
				`[{"index":1,"id":"y","function":{"name":"b","arguments":"{}"}}]`},
			"x|a|{};y|b|{}"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := newAccumulator()
			for _, chunk := range c.chunks {
				a.add(decodeChunk(t, chunk))
			}
			var got []string
			for _, call := range a.response().Message.ToolCalls {
				got = append(got, call.ID+"|"+call.Name+"|"+string(call.Arguments))
			}
			if g := strings.Join(got, ";"); g != c.want {
				t.Fatalf("appels = %q, attendu %q", g, c.want)
			}
		})
	}
}

// Un extra_content null dans un morceau suivant n'efface pas la signature.
func TestAccumulatorKeepsSignatureOverNull(t *testing.T) {
	const sig = `{"google":{"thought_signature":"c2ln"}}`
	a := newAccumulator()
	a.add(decodeChunk(t, `[{"id":"x","extra_content":`+sig+`,"function":{"name":"a","arguments":"{"}}]`))
	a.add(decodeChunk(t, `[{"id":"x","extra_content":null,"function":{"arguments":"}"}}]`))
	calls := a.response().Message.ToolCalls
	if len(calls) != 1 || string(calls[0].Extra) != sig {
		t.Fatalf("appels = %+v", calls)
	}
}

func decodeChunk(t *testing.T, toolCalls string) wireResponse {
	t.Helper()
	var w wireResponse
	if err := json.Unmarshal([]byte(`{"choices":[{"delta":{"tool_calls":`+toolCalls+`}}]}`), &w); err != nil {
		t.Fatal(err)
	}
	return w
}
