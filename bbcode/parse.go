package bbcode

import (
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Kind string

const (
	Text          Kind = "text"
	Bold          Kind = "bold"
	Italic        Kind = "italic"
	Underline     Kind = "underline"
	Strike        Kind = "strike"
	Break         Kind = "break"
	Link          Kind = "link"
	ImageLink     Kind = "imageLink"
	Quote         Kind = "quote"
	Spoiler       Kind = "spoiler"
	Code          Kind = "code"
	Pre           Kind = "pre"
	OrderedList   Kind = "orderedList"
	UnorderedList Kind = "unorderedList"
	ListItem      Kind = "listItem"
	Table         Kind = "table"
	TableRow      Kind = "tableRow"
	TableHeader   Kind = "tableHeader"
	TableCell     Kind = "tableCell"
	Align         Kind = "align"
	Color         Kind = "color"
	Size          Kind = "size"
)

type Node struct {
	Kind     Kind   `json:"kind"`
	Text     string `json:"text,omitempty"`
	Href     string `json:"href,omitempty"`
	Value    string `json:"value,omitempty"`
	Size     int    `json:"size,omitempty"`
	Children []Node `json:"children,omitempty"`
}

const (
	maxInputRunes = 100_000
	maxDepth      = 50
)

var (
	tagPattern      = regexp.MustCompile(`\[[ \t]*(/?)([a-zA-Z]+|\*)[ \t]*(?:=([^\[\]]*))?\]`)
	linkPattern     = regexp.MustCompile(`(?i)https?://[^\s<>"'\\]+`)
	entityPattern   = regexp.MustCompile(`&(?:[a-zA-Z][a-zA-Z0-9]*|#[0-9]+|#[xX][0-9a-fA-F]+);`)
	languagePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)
	videoIDPattern  = regexp.MustCompile(`^[a-zA-Z0-9_-]{10,11}$`)
	hexColorPattern = regexp.MustCompile(`^#(?:[a-fA-F0-9]{3}|[a-fA-F0-9]{6}|[a-fA-F0-9]{8})$`)
)

var tagKinds = map[string]Kind{
	"b": Bold, "i": Italic, "u": Underline, "s": Strike, "br": Break,
	"url": Link, "img": ImageLink, "youtube": Link, "quote": Quote, "spoiler": Spoiler,
	"code": Code, "pre": Pre, "list": UnorderedList, "ul": UnorderedList,
	"ol": OrderedList, "li": ListItem, "table": Table, "tr": TableRow,
	"th": TableHeader, "td": TableCell, "center": Align, "left": Align,
	"right": Align, "color": Color, "size": Size,
}

var namedColors = map[string]string{
	"black": "#000000", "white": "#ffffff", "red": "#dc2626", "green": "#16a34a",
	"blue": "#2563eb", "yellow": "#ca8a04", "orange": "#ea580c", "purple": "#9333ea",
	"gray": "#6b7280", "grey": "#6b7280",
}

type tag struct {
	index      int
	start, end int
	closing    bool
	name       string
	value      string
	kind       Kind
	pair       int
}

func Parse(input string) []Node {
	if input == "" {
		return []Node{}
	}
	if len(input) > maxInputRunes*utf8.UTFMax ||
		(len(input) > maxInputRunes && utf8.RuneCountInString(input) > maxInputRunes) {
		return []Node{{Kind: Text, Text: input}}
	}

	tags := tokenize(input)
	return render(input, tags, 0, len(input), 0, true)
}

func tokenize(input string) []tag {
	matches := tagPattern.FindAllStringSubmatchIndex(input, -1)
	tags := make([]tag, len(matches))
	rawClosings := make(map[string]int)
	for i := len(matches) - 1; i >= 0; i-- {
		match := matches[i]
		name := strings.ToLower(input[match[4]:match[5]])
		current := tag{
			index: i, start: match[0], end: match[1], closing: match[2] != match[3],
			name: name, kind: tagKinds[name], pair: -1,
		}
		if match[6] != -1 {
			current.value = strings.TrimSpace(input[match[6]:match[7]])
			if current.closing {
				current.kind = ""
			}
		}
		if isRaw(current) {
			if current.closing {
				rawClosings[name] = i
			} else if closing, ok := rawClosings[name]; ok {
				current.pair = closing
			}
		}
		if current.closing && current.name == "url" && current.kind == Link {
			rawClosings[name] = i
		}
		tags[i] = current
	}
	pairTags(tags)
	return tags
}

func isRaw(current tag) bool {
	switch current.kind {
	case Code, Pre, ImageLink:
		return true
	case Link:
		return current.name == "youtube" || !current.closing && current.value == ""
	default:
		return false
	}
}

func pairTags(tags []tag) {
	active := make(map[string]int)
	stack := make([]int, 0)
	previous := make([]int, len(tags))
	for i := 0; i < len(tags); i++ {
		current := &tags[i]
		switch {
		case current.kind == "" || current.kind == Break:
			continue
		case !current.closing && isRaw(*current):
			if current.pair >= 0 {
				i = current.pair
			}
		case !current.closing:
			prior, ok := active[current.name]
			if !ok {
				prior = -1
			}
			previous[i] = prior
			active[current.name] = len(stack)
			stack = append(stack, i)
		default:
			stackIndex, ok := active[current.name]
			if !ok {
				continue
			}
			open := stack[stackIndex:]
			if len(open) > 1 && closesTogether(tags, open, i) {
				for j, index := range open {
					tags[index].pair = i + len(open) - 1 - j
				}
				i += len(open) - 1
			} else {
				tags[open[0]].pair = i
			}
			for j := len(stack) - 1; j >= stackIndex; j-- {
				index := stack[j]
				prior := previous[index]
				if prior == -1 {
					delete(active, tags[index].name)
				} else {
					active[tags[index].name] = prior
				}
			}
			stack = stack[:stackIndex]
		}
	}
}

// Some posters close adjacent styles in opening order, e.g. [color=green][b]...[/color][/b].
func closesTogether(tags []tag, open []int, start int) bool {
	if len(tags)-start < len(open) {
		return false
	}
	counts := make(map[Kind]int)
	for _, index := range open {
		switch kind := tags[index].kind; kind {
		case Bold, Italic, Underline, Strike, Color, Size:
			counts[kind]++
		default:
			return false
		}
	}
	for i := start; i < start+len(open); i++ {
		if !tags[i].closing || counts[tags[i].kind] == 0 || (i > start && tags[i-1].end != tags[i].start) {
			return false
		}
		counts[tags[i].kind]--
	}
	return true
}

func decodeEntities(text string) string {
	if !strings.Contains(text, "&") {
		return text
	}
	return entityPattern.ReplaceAllStringFunc(text, html.UnescapeString)
}

func render(input string, tags []tag, start, end, depth int, allowLinks bool) []Node {
	nodes := make([]Node, 0)
	if depth >= maxDepth {
		return addText(nodes, input[start:end], false)
	}

	for i := 0; i < len(tags); i++ {
		current := tags[i]
		nodes = addText(nodes, decodeEntities(input[start:current.start]), allowLinks)
		start = current.end

		switch {
		case current.kind == Break && !current.closing:
			nodes = append(nodes, Node{Kind: Break})
		case current.kind == "" || current.closing || current.pair < 0:
			nodes = addText(nodes, input[current.start:current.end], false)
		default:
			pair := current.pair - tags[0].index
			closing := tags[pair]
			node, ok := renderTag(input, current, tags[i+1:pair], closing.start, depth, allowLinks)
			if ok {
				nodes = append(nodes, node)
			} else {
				nodes = addText(nodes, input[current.start:closing.end], false)
			}
			start = closing.end
			i = pair
		}
	}
	return addText(nodes, decodeEntities(input[start:end]), allowLinks)
}

func renderTag(input string, current tag, inner []tag, end, depth int, allowLinks bool) (Node, bool) {
	node := Node{Kind: current.kind}
	value := strings.Trim(strings.TrimSpace(current.value), "\"'")
	text := input[current.end:end]

	switch current.kind {
	case ImageLink:
		node.Href = safeURL(decodeEntities(text))
		if !allowLinks {
			return Node{Kind: Text, Text: "Image link"}, node.Href != ""
		}
		node.Text = "View image"
		return node, node.Href != ""
	case Link:
		if !allowLinks {
			return Node{}, false
		}
		if current.name == "youtube" {
			id := strings.TrimSpace(text)
			if !videoIDPattern.MatchString(id) {
				return Node{}, false
			}
			node.Href = "https://www.youtube.com/watch?v=" + id
			node.Text = "Watch on YouTube (" + id + ")"
			return node, true
		}
		if value == "" {
			text = decodeEntities(text)
			node.Href = safeURL(text)
			node.Text = strings.TrimSpace(text)
			return node, node.Href != ""
		}
		node.Href = safeURL(decodeEntities(value))
		if node.Href == "" {
			return Node{}, false
		}
		allowLinks = false
	case Code, Pre:
		node.Text = text
		if current.kind == Code && languagePattern.MatchString(value) {
			node.Value = value
		}
		return node, true
	case Quote, Spoiler:
		node.Value = decodeEntities(value)
	case Align:
		node.Value = current.name
	case Color:
		node.Value = namedColors[strings.ToLower(value)]
		if node.Value == "" && hexColorPattern.MatchString(value) {
			node.Value = value
		}
		if node.Value == "" {
			return Node{}, false
		}
	case Size:
		size, err := strconv.Atoi(value)
		if err != nil || size < 8 || size > 72 {
			return Node{}, false
		}
		node.Size = size
	case OrderedList, UnorderedList:
		if current.name == "list" && value != "" {
			node.Kind = OrderedList
		}
		node.Children = renderList(input, inner, current.end, end, depth+1, allowLinks)
		return node, true
	}
	node.Children = render(input, inner, current.end, end, depth+1, allowLinks)
	return node, true
}

func renderList(input string, tags []tag, start, end, depth int, allowLinks bool) []Node {
	items := make([]Node, 0)
	if depth >= maxDepth {
		return []Node{{Kind: ListItem, Children: addText(nil, input[start:end], false)}}
	}
	startTag := 0
	foundStar := false
	for i := 0; i < len(tags); i++ {
		current := tags[i]
		if current.pair >= 0 {
			i = current.pair - tags[0].index
			continue
		}
		if current.name != "*" || current.closing {
			continue
		}
		if foundStar || strings.TrimSpace(input[start:current.start]) != "" {
			items = append(items, Node{Kind: ListItem, Children: render(input, tags[startTag:i], start, current.start, depth, allowLinks)})
		}
		foundStar = true
		startTag = i + 1
		start = current.end
	}

	last := render(input, tags[startTag:], start, end, depth, allowLinks)
	if foundStar {
		return append(items, Node{Kind: ListItem, Children: last})
	}
	for _, node := range last {
		if node.Kind == ListItem {
			return last
		}
	}
	if len(last) > 0 {
		return []Node{{Kind: ListItem, Children: last}}
	}
	return items
}

func addText(nodes []Node, text string, allowLinks bool) []Node {
	if text == "" {
		return nodes
	}
	if !allowLinks {
		return append(nodes, Node{Kind: Text, Text: text})
	}

	position := 0
	for _, match := range linkPattern.FindAllStringIndex(text, -1) {
		label := strings.TrimRight(text[match[0]:match[1]], ".,;:!?)")
		href := safeURL(label)
		if href == "" {
			continue
		}
		nodes = addText(nodes, text[position:match[0]], false)
		nodes = append(nodes, Node{Kind: Link, Href: href, Text: label})
		position = match[0] + len(label)
	}
	return addText(nodes, text[position:], false)
}

func safeURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.ContainsRune(raw, '\\') || strings.IndexFunc(raw, func(character rune) bool {
		return unicode.IsSpace(character) || unicode.IsControl(character)
	}) >= 0 {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" || parsed.Opaque != "" ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") {
		return ""
	}
	parsed.Host = strings.ToLower(parsed.Host)
	return parsed.String()
}
