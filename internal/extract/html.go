package extract

import "strings"

// Node is the small part of a DOM the extraction needs: a tag, its attributes,
// children and text. A dependency-free parser keeps the binary and the supply
// chain small; the provider only ever reads the answer block of one page.
type Node struct {
	Tag      string
	Attrs    map[string]string
	Children []*Node
	Parent   *Node
	Text     string // set for text nodes
}

var voidElements = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true,
	"img": true, "input": true, "link": true, "meta": true, "param": true,
	"source": true, "track": true, "wbr": true,
}

// Parse builds a tree from an HTML fragment.
func Parse(html string) *Node {
	root := &Node{Tag: "#root", Attrs: map[string]string{}}
	stack := []*Node{root}
	for index := 0; index < len(html); {
		rest := html[index:]
		if strings.HasPrefix(rest, "<!--") {
			end := strings.Index(rest, "-->")
			if end < 0 {
				break
			}
			index += end + 3
			continue
		}
		if rest[0] == '<' {
			if strings.HasPrefix(rest, "<!") || strings.HasPrefix(rest, "<?") {
				end := strings.IndexByte(rest, '>')
				if end < 0 {
					break
				}
				index += end + 1
				continue
			}
			end := strings.IndexByte(rest, '>')
			if end < 0 {
				break
			}
			raw := strings.TrimSpace(rest[1:end])
			index += end + 1
			closing := strings.HasPrefix(raw, "/")
			raw = strings.TrimPrefix(raw, "/")
			selfClosing := strings.HasSuffix(raw, "/")
			raw = strings.TrimSuffix(raw, "/")
			name, attrs := parseTag(raw)
			if name == "" {
				continue
			}
			if closing {
				for depth := len(stack) - 1; depth > 0; depth-- {
					if strings.EqualFold(stack[depth].Tag, name) {
						stack = stack[:depth]
						break
					}
				}
				continue
			}
			parent := stack[len(stack)-1]
			node := &Node{Tag: strings.ToLower(name), Attrs: attrs, Parent: parent}
			parent.Children = append(parent.Children, node)
			if !selfClosing && !voidElements[node.Tag] {
				stack = append(stack, node)
			}
			continue
		}
		next := strings.IndexByte(rest, '<')
		text := rest
		if next < 0 {
			index = len(html)
		} else {
			text = rest[:next]
			index += next
		}
		if strings.TrimSpace(text) != "" {
			parent := stack[len(stack)-1]
			parent.Children = append(parent.Children, &Node{Text: decodeEntities(text), Parent: parent})
		}
	}
	return root
}

// parseTag splits `<h3 data-ignore-copy class="x">` into a name and attributes.
func parseTag(raw string) (string, map[string]string) {
	attrs := map[string]string{}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", attrs
	}
	name := raw
	rest := ""
	if end := strings.IndexAny(raw, " \t\r\n"); end >= 0 {
		name = raw[:end]
		rest = raw[end:]
	}
	for {
		rest = strings.TrimLeft(rest, " \t\r\n")
		if rest == "" {
			break
		}
		var attrName, attrValue string
		equals := strings.IndexByte(rest, '=')
		if equals < 0 {
			if space := strings.IndexAny(rest, " \t\r\n"); space >= 0 {
				attrName, rest = rest[:space], rest[space:]
			} else {
				attrName, rest = rest, ""
			}
		} else {
			attrName = strings.TrimSpace(rest[:equals])
			rest = strings.TrimLeft(rest[equals+1:], " \t\r\n")
			if rest != "" && (rest[0] == '"' || rest[0] == '\'') {
				quote := rest[0]
				if end := strings.IndexByte(rest[1:], quote); end >= 0 {
					attrValue, rest = rest[1:end+1], rest[end+2:]
				} else {
					attrValue, rest = rest[1:], ""
				}
			} else if space := strings.IndexAny(rest, " \t\r\n"); space >= 0 {
				attrValue, rest = rest[:space], rest[space:]
			} else {
				attrValue, rest = rest, ""
			}
		}
		if attrName != "" {
			attrs[strings.ToLower(attrName)] = decodeEntities(attrValue)
		}
	}
	return name, attrs
}

func decodeEntities(value string) string {
	replacer := strings.NewReplacer(
		"&lt;", "<", "&gt;", ">", "&quot;", "\"", "&#39;", "'", "&nbsp;", " ", "&amp;", "&",
	)
	return replacer.Replace(value)
}

// TextContent is the readable text of a node and everything below it.
func (node *Node) TextContent() string {
	if node == nil {
		return ""
	}
	if node.Text != "" {
		return node.Text
	}
	parts := make([]string, 0, len(node.Children))
	for _, child := range node.Children {
		if text := strings.TrimSpace(child.TextContent()); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, " ")
}

// FindAll returns every node below root that matches a simple selector: a tag,
// an attribute, a tag with an attribute, and comma-separated alternatives.
func FindAll(root *Node, selector string) []*Node {
	found := []*Node{}
	visit(root, func(node *Node) {
		for _, part := range strings.Split(selector, ",") {
			if matchSimple(node, part) {
				found = append(found, node)
				return
			}
		}
	})
	return found
}

func visit(node *Node, callback func(*Node)) {
	if node == nil {
		return
	}
	if node.Tag != "" && node.Tag != "#root" {
		callback(node)
	}
	for _, child := range node.Children {
		visit(child, callback)
	}
}

func matchSimple(node *Node, selector string) bool {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return false
	}
	if selector == "*" {
		return true
	}
	tag := selector
	rest := ""
	if open := strings.IndexByte(selector, '['); open >= 0 {
		tag, rest = selector[:open], selector[open:]
	}
	if tag != "" && !strings.EqualFold(node.Tag, tag) {
		return false
	}
	for rest != "" {
		if rest[0] != '[' {
			return false
		}
		end := strings.IndexByte(rest, ']')
		if end < 0 {
			return false
		}
		body, tail := rest[1:end], rest[end+1:]
		name, value, hasValue := strings.Cut(body, "=")
		actual, ok := node.Attrs[strings.ToLower(strings.TrimSpace(name))]
		if !ok {
			return false
		}
		if hasValue && actual != strings.Trim(strings.TrimSpace(value), `"'`) {
			return false
		}
		rest = tail
	}
	return true
}
