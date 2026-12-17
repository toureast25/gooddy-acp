package aimode

import (
	"net/url"
	"strings"

	"gooddy-acp/internal/jsonx"
)

// answerHTMLScript returns the answer block of the page, cleaned so it can be
// saved as a test fixture: no scripts, styles or external references, only the
// markup the selectors have to find.
const answerHTMLScript = `(() => {
    const block = document.querySelector('[data-subtree="aimc"]') || document.querySelector('[data-subtree="aimfl"]');
    if (!block || typeof block.cloneNode !== 'function') return '';
    const clone = block.cloneNode(true);
    // Most of an AI Mode answer block is HTML comments carrying JSON payloads:
    // dropping them keeps the fixture small enough to hold the whole code block.
    const comments = [];
    const walker = document.createTreeWalker(clone, 128, null);
    while (walker.nextNode()) comments.push(walker.currentNode);
    for (const comment of comments) {
        if (comment.parentNode) comment.parentNode.removeChild(comment);
    }
    for (const node of clone.querySelectorAll('[style*="display: none"], [style*="display:none"]')) node.remove();
    for (const node of clone.querySelectorAll('script, style, link, img, svg, video, audio, iframe')) node.remove();
    for (const node of clone.querySelectorAll('[src], [href], [srcset], [ping]')) {
        node.removeAttribute('src');
        node.removeAttribute('href');
        node.removeAttribute('srcset');
        node.removeAttribute('ping');
    }
    // An answer with a code block is much bigger than a one-word answer, and a
    // fixture cut in the middle of that block would test nothing.
    return String(clone.outerHTML || '').slice(0, 80000);
})()`

// AnswerHTML returns the markup of the answer block, ready to be written as a
// fixture for the extraction tests.
func (b *Browser) AnswerHTML() (string, error) {
	value, err := b.evaluate(answerHTMLScript)
	if err != nil {
		return "", err
	}
	markup, _ := value.(string)
	return markup, nil
}

// codeReportScript reports how the answer marks up its code. A code block that
// never reaches the serialized markdown is invisible in the chat, so the report
// names every candidate element with the properties that make the serializer
// skip it: role, aria-hidden, hidden, display, white-space, shadow root, and
// whether it is inside the root the serializer reads.
const codeReportScript = `(() => {` + answerRootPicker + `
  const describe = (el) => {
    const tag = el.tagName.toLowerCase();
    const id = el.getAttribute('id') || '';
    const cls = String(el.getAttribute('class') || '').split(/\s+/).filter(Boolean).slice(0, 2).join('.');
    const role = el.getAttribute('role') || '';
    const aria = el.getAttribute('aria-hidden') || '';
    let display = '';
    try { display = String(getComputedStyle(el).display || ''); } catch (error) {}
    const extra = [];
    if (role) extra.push('role=' + role);
    if (aria) extra.push('aria-hidden=' + aria);
    if (display) extra.push('display=' + display);
    return tag + (id ? '#' + id : '') + (cls ? '.' + cls : '') + (extra.length ? ' [' + extra.join(' ') + ']' : '');
  };
  const chainOf = (el) => {
    const parts = [];
    let node = el;
    while (node && node.nodeType === 1 && parts.length < 16) {
      parts.push(describe(node));
      if (node === __head) break;
      node = node.parentElement;
    }
    return parts.reverse().join(' > ');
  };
  const styleOf = (el) => {
    try { return getComputedStyle(el); } catch (error) { return null; }
  };
  const scope = __aimc || __parent || document.body;
  const found = scope ? Array.from(scope.querySelectorAll('pre, code, [class*="code" i]')) : [];
  const rows = [];
  for (const el of found) {
    if (el.tagName === 'SCRIPT' || el.tagName === 'STYLE') continue;
    const style = styleOf(el);
    const text = String(el.innerText || el.textContent || '');
    rows.push({
      chain: chainOf(el),
      tag: el.tagName.toLowerCase(),
      role: el.getAttribute('role') || '',
      ariaHidden: el.getAttribute('aria-hidden') || '',
      hiddenAttr: el.hidden ? 'hidden' : '',
      display: style ? String(style.display || '') : '',
      whiteSpace: style ? String(style.whiteSpace || '') : '',
      shadow: el.shadowRoot ? 'shadow' : '',
      inParent: __parent ? __parent.contains(el) : false,
      inAimc: __aimc ? __aimc.contains(el) : false,
      inAimfl: typeof el.closest === 'function' && el.closest('[data-subtree="aimfl"]') ? true : false,
      textLength: text.length,
      sample: text.replace(/\s+/g, ' ').trim().slice(0, 90),
    });
    if (rows.length >= 40) break;
  }
  return {
    rows: rows,
    found: found.length,
    head: __head ? String(__head.innerText || '').replace(/\s+/g, ' ').trim().slice(0, 120) : '',
    parent: __parent ? true : false,
    aimc: __aimc ? true : false,
  };
})()`

// CodeBlock is one candidate code element of the answer, as the page reports it.
type CodeBlock struct {
	Chain      string
	Tag        string
	Role       string
	AriaHidden string
	Hidden     string
	Display    string
	WhiteSpace string
	Shadow     string
	InParent   bool
	InAimc     bool
	InAimfl    bool
	TextLength int
	Sample     string
}

// CodeReport is the code-block part of a page inspection.
type CodeReport struct {
	Heading  string
	Parent   bool
	Aimc     bool
	Found    int
	Elements []CodeBlock
}

// CodeBlocks reports every code candidate of the answer block and how the
// serializer's root relates to it.
func (b *Browser) CodeBlocks() (CodeReport, error) {
	value, err := b.evaluate(codeReportScript)
	if err != nil {
		return CodeReport{}, err
	}
	object, err := jsonx.Object(value)
	if err != nil {
		return CodeReport{}, err
	}
	report := CodeReport{
		Heading: jsonx.String(object["head"]),
		Parent:  jsonx.Bool(object["parent"]),
		Aimc:    jsonx.Bool(object["aimc"]),
		Found:   int(jsonx.Int(object["found"])),
	}
	rows, _ := object["rows"].([]any)
	for _, row := range rows {
		item, _ := jsonx.Object(row)
		report.Elements = append(report.Elements, CodeBlock{
			Chain:      jsonx.String(item["chain"]),
			Tag:        jsonx.String(item["tag"]),
			Role:       jsonx.String(item["role"]),
			AriaHidden: jsonx.String(item["ariaHidden"]),
			Hidden:     jsonx.String(item["hiddenAttr"]),
			Display:    jsonx.String(item["display"]),
			WhiteSpace: jsonx.String(item["whiteSpace"]),
			Shadow:     jsonx.String(item["shadow"]),
			InParent:   jsonx.Bool(item["inParent"]),
			InAimc:     jsonx.Bool(item["inAimc"]),
			InAimfl:    jsonx.Bool(item["inAimfl"]),
			TextLength: int(jsonx.Int(item["textLength"])),
			Sample:     jsonx.String(item["sample"]),
		})
	}
	return report, nil
}

// answerMarkdownScript serializes the answer block with the same function the
// snapshot uses, so a diagnostic run shows exactly what Coddy would receive.
const answerMarkdownScript = `(() => {` + markdownSource + answerRootPicker + `
  const out = { root: 'none', length: 0, markdown: '', error: '' };
  const root = __parent;
  if (!root) return out;
  out.root = 'head.parentElement';
  try {
    const markdown = gooddyMarkdownOf(root);
    out.markdown = markdown;
    out.length = markdown.length;
  } catch (error) {
    out.error = String((error && error.message) || error);
  }
  return out;
})()`

// AnswerMarkdown returns the serialized answer block, the way the snapshot
// builds it, together with the page-side error when the script failed.
func (b *Browser) AnswerMarkdown() (markdown string, scriptError string, err error) {
	value, err := b.evaluate(answerMarkdownScript)
	if err != nil {
		return "", "", err
	}
	object, err := jsonx.Object(value)
	if err != nil {
		return "", "", err
	}
	return jsonx.String(object["markdown"]), jsonx.String(object["error"]), nil
}

// conversationLinkScript reads the address of this dialogue from the AI Mode
// sidebar. Only an anchor that carries a thread token counts: a plain search
// link (q= with udm=50) starts a brand new conversation, which is exactly what
// the link in the chat must not do. The current thread wins over the rest.
const conversationLinkScript = `(() => {
    const token = /(?:mtid|mstk|vsrid|gsessionid)=/;
    const found = [];
    for (const anchor of Array.from(document.querySelectorAll('a[href]'))) {
        const href = anchor.getAttribute('href') || '';
        if (!token.test(href)) continue;
        let absolute = '';
        try {
            absolute = new URL(href, location.origin).toString();
        } catch (error) {
            continue;
        }
        if (anchor.getAttribute('aria-current') === 'page') return absolute;
        found.push(absolute);
        if (found.length >= 20) break;
    }
    return found.length ? found[0] : '';
})()`

// IsThreadURL reports whether an address carries a token of a Google AI Mode
// thread. Only such an address reopens the conversation; a bare search URL
// (q= plus udm=50) always starts a new one.
func IsThreadURL(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return false
	}
	query := parsed.Query()
	for _, key := range []string{"mtid", "mstk", "vsrid", "gsessionid"} {
		if strings.TrimSpace(query.Get(key)) != "" {
			return true
		}
	}
	return false
}

// linkCandidatesScript lists every address the page offers for a search or a
// thread: the address bar first, then the anchors that carry a thread token or
// the AI Mode search parameters. Looking at real markup is the only way to tell
// a thread address from an ordinary search link.
const linkCandidatesScript = `(() => {
    const rows = [{href: location.href, text: document.title || '', current: true, role: 'location', parent: ''}];
    for (const anchor of Array.from(document.querySelectorAll('a[href]'))) {
        const href = anchor.getAttribute('href') || '';
        if (!/mtid=|mstk=|vsrid=|gsessionid=|udm=50/.test(href)) continue;
        const label = (anchor.getAttribute('aria-label') || anchor.textContent || '').replace(/\s+/g, ' ').trim();
        rows.push({
            href: href,
            text: label.slice(0, 120),
            current: anchor.getAttribute('aria-current') === 'page',
            role: anchor.getAttribute('role') || '',
            parent: (anchor.parentElement && anchor.parentElement.getAttribute('role')) || ''
        });
        if (rows.length >= 40) break;
    }
    return rows;
})()`

// LinkCandidate is one address the page offers: the address bar itself and the
// anchors that look like a search or a thread.
type LinkCandidate struct {
	Href    string
	Text    string
	Current bool
	Role    string
	Parent  string
}

// LinkCandidates reports the addresses the page offers, so a live run shows
// which of them actually carries the thread tokens.
func (b *Browser) LinkCandidates() ([]LinkCandidate, error) {
	value, err := b.evaluate(linkCandidatesScript)
	if err != nil {
		return nil, err
	}
	rows, ok := value.([]any)
	if !ok {
		return nil, nil
	}
	candidates := make([]LinkCandidate, 0, len(rows))
	for _, row := range rows {
		object, _ := jsonx.Object(row)
		candidates = append(candidates, LinkCandidate{
			Href:    jsonx.String(object["href"]),
			Text:    jsonx.String(object["text"]),
			Current: jsonx.Bool(object["current"]),
			Role:    jsonx.String(object["role"]),
			Parent:  jsonx.String(object["parent"]),
		})
	}
	return candidates, nil
}

// historyScript opens the AI Mode history panel and lists the threads it shows.
// History lives in the Google account, so a thread listed here is the same one
// another browser signed into that account can open.
const historyScript = `(async () => {
    const label = (node) => String(node.getAttribute('aria-label') || node.textContent || '').replace(/\s+/g, ' ').trim();
    const triggers = Array.from(document.querySelectorAll('button, [role="button"], a[href]'))
        .filter((node) => /history|истори/i.test(label(node)));
    let opened = false;
    if (triggers.length) {
        triggers[0].click();
        opened = true;
        await new Promise((resolve) => setTimeout(resolve, 1800));
    }
    const token = /(?:mtid|mstk|vsrid|gsessionid)=/;
    const rows = [];
    for (const anchor of Array.from(document.querySelectorAll('a[href]'))) {
        const href = anchor.getAttribute('href') || '';
        if (!href || href === '#') continue;
        let absolute = '';
        try {
            absolute = new URL(href, location.origin).toString();
        } catch (error) {
            continue;
        }
        rows.push({
            href: absolute,
            text: label(anchor).slice(0, 120),
            current: token.test(href),
            role: anchor.getAttribute('aria-current') === 'page' ? 'current' : '',
            parent: (anchor.parentElement && anchor.parentElement.getAttribute('role')) || ''
        });
        if (rows.length >= 40) break;
    }
    return {opened: opened, triggers: triggers.map(label).slice(0, 10), entries: rows};
})()`

// HistoryThreads opens the AI Mode history panel and reports the threads it
// shows, plus the labels of the controls that were tried.
func (b *Browser) HistoryThreads() (bool, []string, []LinkCandidate, error) {
	value, err := b.evaluate(historyScript)
	if err != nil {
		return false, nil, nil, err
	}
	object, err := jsonx.Object(value)
	if err != nil {
		return false, nil, nil, err
	}
	triggers := make([]string, 0, 8)
	if rows, ok := object["triggers"].([]any); ok {
		for _, row := range rows {
			triggers = append(triggers, jsonx.String(row))
		}
	}
	entries := make([]LinkCandidate, 0, 8)
	if rows, ok := object["entries"].([]any); ok {
		for _, row := range rows {
			entry, _ := jsonx.Object(row)
			entries = append(entries, LinkCandidate{
				Href:    jsonx.String(entry["href"]),
				Text:    jsonx.String(entry["text"]),
				// Current marks an address that carries a thread token: the
				// history entries themselves are buttons without a URL.
				Current: jsonx.Bool(entry["current"]),
				Role:    jsonx.String(entry["role"]),
				Parent:  jsonx.String(entry["parent"]),
			})
		}
	}
	return jsonx.Bool(object["opened"]), triggers, entries, nil
}

// ConversationLink is the sidebar address of the current dialogue, or an empty
// string when the page does not expose one.
func (b *Browser) ConversationLink() string {
	value, err := b.evaluate(conversationLinkScript)
	if err != nil {
		return ""
	}
	link, _ := value.(string)
	return strings.TrimSpace(link)
}

// Reset opens a fresh AI Mode page. A follow-up message in a dialogue that has
// just answered is unreliable — the input sometimes never accepts the text —
// so a self-contained round starts from a clean page instead.
func (b *Browser) Reset() error {
	return b.Navigate(b.config.URL)
}
