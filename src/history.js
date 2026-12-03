// Coddy compacts long conversations and resends the compacted transcript as a
// regular user message:
//
//   The conversation so far, which you are continuing. Answer the last user message.
//
//   ## User
//   ...
//   ## User (the message to answer)
//   <the actual new message>
//
// Google AI Mode already keeps the dialogue on its side, and the transcript is
// large enough to hit the prompt-length limit (GOODDY_GOOGLE_PROMPT_MAX_CHARS,
// 8192 by default). The provider therefore either drops the transcript
// (GOODDY_HISTORY=2) or forwards it as an attachment file (GOODDY_HISTORY=1),
// sending only the real message as the prompt text.

const CONVERSATION_HEAD = /^The conversation so far, which you are continuing\b/im;
const ANSWER_MARKER = /^##[ \t]*(?:User|Пользователь)[ \t]*\((?:the message to answer|сообщение, на которое нужно ответить)\)[ \t]*$/im;

function splitHistoryPrompt(text) {
    const value = String(text || '');
    if (!CONVERSATION_HEAD.test(value)) return null;
    const marker = ANSWER_MARKER.exec(value);
    if (!marker) return null;
    const message = value.slice(marker.index + marker[0].length).trim();
    const history = value.slice(0, marker.index).trim();
    if (!message || !history) return null;
    return { history, message };
}

module.exports = { splitHistoryPrompt };
