package aimode

import "strings"

// answerHTMLScript returns the answer block of the page, cleaned so it can be
// saved as a test fixture: no scripts, styles or external references, only the
// markup the selectors have to find.
const answerHTMLScript = `(() => {
    const block = document.querySelector('[data-subtree="aimc"]') || document.querySelector('[data-subtree="aimfl"]');
    if (!block || typeof block.cloneNode !== 'function') return '';
    const clone = block.cloneNode(true);
    for (const node of clone.querySelectorAll('script, style, link, img, svg, video, audio, iframe')) node.remove();
    for (const node of clone.querySelectorAll('[src], [href], [srcset], [ping]')) {
        node.removeAttribute('src');
        node.removeAttribute('href');
        node.removeAttribute('srcset');
        node.removeAttribute('ping');
    }
    return String(clone.outerHTML || '').slice(0, 12000);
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

// conversationLinkScript reads the address of this dialogue from the AI Mode
// sidebar. The address bar only holds the search URL, and opening that URL
// starts a brand new conversation, so the sidebar entry is the link that
// actually reopens the original one.
const conversationLinkScript = `(() => {
    const anchors = Array.from(document.querySelectorAll('[role="listitem"] a[href], a[href*="vsrid"], a[href*="udm=50"]'));
    for (const anchor of anchors) {
        const href = anchor.getAttribute('href') || '';
        if (href.length < 12) continue;
        try {
            return new URL(href, location.origin).toString();
        } catch (error) {}
    }
    return '';
})()`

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
