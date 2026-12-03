// Google AI Mode appends its own file-card UI to the answer ("- Ваш файл",
// a lone bullet, "Показать больше"). It is a separate trailing block, not part
// of the answer, and must not reach Coddy. Only a block that ends the answer and
// is separated from it by a blank line is removed; an artifact-like line inside
// the answer is left alone.
const ARTIFACT_LINE = /^\s*(?:[-*•·]\s*)?(?:ваш файл|your file|показать больше|show more|показать ещё)\s*$/i;
const BULLET_ONLY = /^\s*[-*•·]\s*$/;

function isArtifactLine(line) {
    return ARTIFACT_LINE.test(line) || BULLET_ONLY.test(line);
}

function cleanAnswerText(text) {
    const lines = String(text || '').replace(/\r/g, '').split('\n');
    let end = lines.length;
    while (end > 0 && !lines[end - 1].trim()) end--;
    let start = end;
    while (start > 0 && (isArtifactLine(lines[start - 1]) || !lines[start - 1].trim())) start--;
    const trailing = lines.slice(start, end);
    const hasArtifact = trailing.some(isArtifactLine);
    if (hasArtifact) {
        // `start` is the first line of the trailing block: a blank line when
        // the block is separated from the answer, the artifact itself when it
        // is glued to the last paragraph. Only the separated form is the card.
        const separated = start === 0 || !String(lines[start] || '').trim();
        if (separated) {
            let cut = start;
            while (cut > 0 && !lines[cut - 1].trim()) cut--;
            lines.splice(cut);
        }
    }
    return lines.join('\n').trim();
}

function couldBecomeArtifact(text) {
    const value = String(text || '').trim().toLowerCase();
    if (!value) return true;
    if (/^[-*•·]?$/.test(value)) return true;
    const withoutBullet = value.replace(/^[-*•·]\s*/, '');
    return 'ваш файл'.startsWith(withoutBullet)
        || 'your file'.startsWith(withoutBullet)
        || 'показать больше'.startsWith(withoutBullet)
        || 'show more'.startsWith(withoutBullet);
}

// A line-buffered filter for streamed answers. Artifact-like lines are held
// until a real line proves they are part of the answer, or until finish proves
// they are the trailing card; normal text is passed through immediately.
class AnswerArtifactFilter {
    constructor() {
        this.buffer = '';
        this.pending = [];
        this.pendingArtifact = false;
    }

    consume(line) {
        if (isArtifactLine(line)) {
            this.pending.push(line);
            this.pendingArtifact = true;
            return '';
        }
        if (!line.trim() && this.pendingArtifact) {
            this.pending.push(line);
            return '';
        }
        let output = '';
        if (this.pending.length) {
            output += this.pending.join('');
            this.pending = [];
            this.pendingArtifact = false;
        }
        return output + line;
    }

    push(text) {
        this.buffer += String(text || '');
        let output = '';
        let index;
        while ((index = this.buffer.indexOf('\n')) >= 0) {
            const line = this.buffer.slice(0, index + 1);
            this.buffer = this.buffer.slice(index + 1);
            output += this.consume(line);
        }
        if (this.buffer && !couldBecomeArtifact(this.buffer)) {
            if (this.pending.length) {
                output += this.pending.join('');
                this.pending = [];
                this.pendingArtifact = false;
            }
            output += this.buffer;
            this.buffer = '';
        }
        return output;
    }

    finish() {
        const rest = this.buffer;
        this.buffer = '';
        if (this.pendingArtifact) {
            this.pending = [];
            this.pendingArtifact = false;
        }
        if (isArtifactLine(rest)) return '';
        return rest;
    }
}

module.exports = { AnswerArtifactFilter, cleanAnswerText, isArtifactLine };
