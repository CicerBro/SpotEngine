package bbcode

import (
	"app/support/weburl"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestParseFormatting(t *testing.T) {
	input := "Hello <script>alert(1)</script> [B]bold [i]both[/i] [b]nested[/b][/B][br][u]under[/u][s]strike[/s]"
	want := []Node{
		{Kind: Text, Text: "Hello <script>alert(1)</script> "},
		{Kind: Bold, Children: []Node{
			{Kind: Text, Text: "bold "},
			{Kind: Italic, Children: []Node{{Kind: Text, Text: "both"}}},
			{Kind: Text, Text: " "},
			{Kind: Bold, Children: []Node{{Kind: Text, Text: "nested"}}},
		}},
		{Kind: Break},
		{Kind: Underline, Children: []Node{{Kind: Text, Text: "under"}}},
		{Kind: Strike, Children: []Node{{Kind: Text, Text: "strike"}}},
	}
	if got := Parse(input); !reflect.DeepEqual(got, want) {
		t.Fatalf("formatting: got %#v, want %#v", got, want)
	}
	nodes := Parse("[size=24]big[/size][color=blue]blue[/color][center]center[/center]")
	if len(nodes) != 3 || nodes[0].Size != 24 || nodes[1].Value != "#2563eb" || nodes[2].Value != "center" {
		t.Fatalf("style arguments: %#v", nodes)
	}
}

func TestParseCrossedFormatting(t *testing.T) {
	cases := map[string]string{
		"[color=green][b]25 connections[/color][/b][br][color=green][b]SSL[/color][/b]": "[color=green][b]25 connections[/b][/color][br][color=green][b]SSL[/b][/color]",
		"[b][i][u]one[/b][/i][/u]": "[b][i][u]one[/u][/i][/b]",
	}
	for input, fixed := range cases {
		if got, want := Parse(input), Parse(fixed); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %#v, want %#v", input, got, want)
		}
	}
}

func TestParseEntities(t *testing.T) {
	input := "[url=https://example.com/?a=1&amp;copy=2]&euro; &#49; &#x26; &amp;euro;[/url]" +
		"&#91;b&#93;&lt;script&gt;&#91;/b&#93;[code]&euro;[/code][pre]&amp;[/pre]"
	want := []Node{
		{Kind: Link, Href: "https://example.com/?a=1&copy=2", Children: []Node{{Kind: Text, Text: "€ 1 & &euro;"}}},
		{Kind: Text, Text: "[b]<script>[/b]"},
		{Kind: Code, Text: "&euro;"},
		{Kind: Pre, Text: "&amp;"},
	}
	if got := Parse(input); !reflect.DeepEqual(got, want) {
		t.Fatalf("entities: got %#v, want %#v", got, want)
	}
}

func TestParseSafeLinks(t *testing.T) {
	cases := map[string]Node{
		"[url=HTTPS://Example.COM/path]Example[/url]":                  {Kind: Link, Href: "https://example.com/path", Children: []Node{{Kind: Text, Text: "Example"}}},
		"[url]https://example.com[/url]":                               {Kind: Link, Href: "https://example.com", Text: "https://example.com"},
		"[img]https://i.example.com/preview.jpg[/img]":                 {Kind: ImageLink, Href: "https://i.example.com/preview.jpg", Text: "View image"},
		"[youtube]abcdefghijk[/youtube]":                               {Kind: Link, Href: "https://www.youtube.com/watch?v=abcdefghijk", Text: "Watch on YouTube (abcdefghijk)"},
		"[url=https://a.example]https://b.example[/url]":               {Kind: Link, Href: "https://a.example", Children: []Node{{Kind: Text, Text: "https://b.example"}}},
		"[url=https://a.example][b]formatted[/b][/url]":                {Kind: Link, Href: "https://a.example", Children: []Node{{Kind: Bold, Children: []Node{{Kind: Text, Text: "formatted"}}}}},
		"[url=https://a.example][img]https://x/banner.gif[/img][/url]": {Kind: Link, Href: "https://a.example", Children: []Node{{Kind: Text, Text: "Image link"}}},
	}
	for input, want := range cases {
		if got := Parse(input); !reflect.DeepEqual(got, []Node{want}) {
			t.Errorf("%s: got %#v, want %#v", input, got, want)
		}
	}

	got := Parse("Check HTTPS://Example.COM/path, now.")
	if len(got) != 3 || got[1].Kind != Link || got[1].Href != "https://example.com/path" || got[2].Text != ", now." {
		t.Fatalf("plain URL: %#v", got)
	}
	got = Parse("https://example.com/?a=1&copy=2&amp;b=3")
	if len(got) != 1 || got[0].Href != "https://example.com/?a=1&copy=2&b=3" {
		t.Fatalf("plain URL with query parameters: %#v", got)
	}
}

func TestParseLeavesUnsafeAndUnknownMarkupAsText(t *testing.T) {
	cases := []string{
		"[url=javascript:alert(1)]x[/url]",
		"[url=javascript&colon;alert(1)]x[/url]",
		"[url=data:text/html,<script>]x[/url]",
		"[url=https:///missing-host]x[/url]",
		"[url=https://:80]x[/url]",
		"[url=https://example.com\\@elsewhere.example]x[/url]",
		"[url=//example.com]x[/url]",
		"[url=file:///tmp/fixture]x[/url]",
		"[img]javascript:void(0)[/img]",
		"[img]//example.com/fixture.png[/img]",
		"[script]evil[/script]",
		"[color=red; expression(1)]x[/color]",
		"[size=99]large[/size]",
		"[b]truncated",
		"[/b]unexpected",
	}
	for _, input := range cases {
		nodes := Parse(input)
		var literal strings.Builder
		for _, node := range nodes {
			if node.Kind != Text || node.Href != "" {
				t.Fatalf("%q rendered non-text: %#v", input, node)
			}
			literal.WriteString(node.Text)
		}
		if literal.String() != input {
			t.Fatalf("%q rendered as %q", input, literal.String())
		}
	}
}

func TestParseListsTablesAndRawBlocks(t *testing.T) {
	input := "[list][*]a[list=1][*]nested[/list][*]b[/list][ol][li]one[/li][li]two[/li][/ol]"
	lists := Parse(input)
	if len(lists) != 2 || lists[0].Kind != UnorderedList || len(lists[0].Children) != 2 ||
		lists[0].Children[0].Children[1].Kind != OrderedList || len(lists[1].Children) != 2 ||
		lists[1].Children[0].Children[0].Text != "one" {
		t.Fatalf("list structure: %#v", lists)
	}
	table := Parse("[table][tr][th]H[/th][td]C[/td][/tr][/table]")
	cells := table[0].Children[0].Children
	if table[0].Kind != Table || table[0].Children[0].Kind != TableRow ||
		cells[0].Kind != TableHeader || cells[1].Kind != TableCell {
		t.Fatalf("table structure: %#v", table)
	}

	got := Parse(`[quote="Alice"][spoiler=Hint][code=go][b]raw[/b][/code][pre]  spaces[/pre][/spoiler][/quote]`)
	if len(got) != 1 || got[0].Value != "Alice" || got[0].Children[0].Value != "Hint" {
		t.Fatalf("quote and spoiler: %#v", got)
	}
	blocks := got[0].Children[0].Children
	if len(blocks) != 2 || blocks[0].Kind != Code || blocks[0].Value != "go" ||
		blocks[0].Text != "[b]raw[/b]" || blocks[1].Kind != Pre || blocks[1].Text != "  spaces" {
		t.Fatalf("raw blocks: %#v", blocks)
	}
}

func TestParseBoundsAndWireShape(t *testing.T) {
	long := "[b]" + strings.Repeat("x", maxInputRunes) + "[/b]"
	if got := Parse(long); !reflect.DeepEqual(got, []Node{{Kind: Text, Text: long}}) {
		t.Fatal("oversized input was parsed as BBCode")
	}
	deep := strings.Repeat("[b]", maxDepth+10) + "leaf" + strings.Repeat("[/b]", maxDepth+10)
	child := Parse(deep)[0]
	for range maxDepth {
		if child.Kind != Bold || len(child.Children) != 1 {
			t.Fatalf("unexpected nesting: %#v", child)
		}
		child = child.Children[0]
	}
	if child.Kind != Text || !strings.Contains(child.Text, "[b]leaf[/b]") {
		t.Fatalf("deep nesting was not preserved as text: %#v", child)
	}
	data, err := json.Marshal(Parse("[size=12][b]text[/b][/size]"))
	if err != nil || string(data) != `[{"kind":"size","size":12,"children":[{"kind":"bold","children":[{"kind":"text","text":"text"}]}]}]` {
		t.Fatalf("typed JSON: %s, %v", data, err)
	}
}

func FuzzParse(f *testing.F) {
	f.Add("[quote=Alice][b]bold [i]italic[/b][/i][/quote]")
	f.Add("[list][*]one[*]two[/list]")
	f.Add("[url=https://example.com]example[/url]")
	f.Add("[color=green][b]&euro;[/color][/b][url=https://example.com][img]https://x/banner.gif[/img][/url]")
	f.Fuzz(func(t *testing.T, input string) {
		nodes := Parse(input)
		pending := append([]Node(nil), nodes...)
		for len(pending) > 0 {
			node := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			if node.Href != "" && weburl.Clean(node.Href) == "" {
				t.Fatalf("unsafe link %q was emitted", node.Href)
			}
			pending = append(pending, node.Children...)
		}
	})
}
