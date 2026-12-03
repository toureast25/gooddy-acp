package aimode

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
