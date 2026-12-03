package aimode

// The page scripts below are the Go counterpart of the snapshot and action
// helpers in src/google-ai-mode.js: find the AI Mode composer, recognise the
// send and stop controls, and read the latest structured answer. They are plain
// expressions so Runtime.evaluate can return their result by value.

const inputPicker = `
  const __visible = (el) => {
    if (!el) return false;
    const rect = el.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return false;
    const style = getComputedStyle(el);
    return style.display !== 'none' && style.visibility !== 'hidden' && style.opacity !== '0';
  };
  const __area = (el) => {
    const rect = el.getBoundingClientRect();
    return Math.max(0, rect.width) * Math.max(0, rect.height);
  };
  const __nameOf = (el) => (el.getAttribute('aria-label') || el.getAttribute('placeholder') || el.getAttribute('title') || el.innerText || '').trim();
  const __inputs = Array.from(document.querySelectorAll('textarea, input, [contenteditable="true"], [role="textbox"], [role="searchbox"]')).filter((el) => {
    if (!__visible(el) || el.disabled) return false;
    if (el.tagName === 'INPUT') {
      const type = (el.getAttribute('type') || '').toLowerCase();
      if (type && ['text', 'search', 'url', 'email', 'tel'].indexOf(type) < 0) return false;
    }
    return true;
  });
  const __named = __inputs.filter((el) => /спросите что-нибудь|ask (?:ai|a question|anything)|what do you want to ask|поиск|search/i.test(__nameOf(el)));
  const __pool = __named.length ? __named : __inputs;
  __pool.sort((left, right) => __area(right) - __area(left));
  const __input = __pool[0] || null;
`

const sendPicker = `
  const __visible = (el) => {
    if (!el) return false;
    const rect = el.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return false;
    const style = getComputedStyle(el);
    return style.display !== 'none' && style.visibility !== 'hidden' && style.opacity !== '0';
  };
  const __area = (el) => {
    const rect = el.getBoundingClientRect();
    return Math.max(0, rect.width) * Math.max(0, rect.height);
  };
  const __nameOf = (el) => (el.getAttribute('aria-label') || el.getAttribute('placeholder') || el.getAttribute('title') || el.innerText || '').trim();
  const __buttons = Array.from(document.querySelectorAll('button, [role="button"]'));
  const __send = __buttons.filter((el) => __visible(el) && !el.disabled && /^(?:отправить|send|submit)$/i.test(__nameOf(el))).sort((left, right) => __area(right) - __area(left))[0] || null;
`

const snapshotScript = `(() => {
  const visible = (el) => {
    if (!el) return false;
    const rect = el.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return false;
    const style = getComputedStyle(el);
    return style.display !== 'none' && style.visibility !== 'hidden' && style.opacity !== '0';
  };
  const area = (el) => {
    const rect = el.getBoundingClientRect();
    return Math.max(0, rect.width) * Math.max(0, rect.height);
  };
  const nameOf = (el) => (el.getAttribute('aria-label') || el.getAttribute('placeholder') || el.getAttribute('title') || el.innerText || '').trim();
  const text = document.body ? document.body.innerText : '';
  const buttons = Array.from(document.querySelectorAll('button, [role="button"]'));
  const inputs = Array.from(document.querySelectorAll('textarea, input, [contenteditable="true"], [role="textbox"], [role="searchbox"]')).filter((el) => {
    if (!visible(el) || el.disabled) return false;
    if (el.tagName === 'INPUT') {
      const type = (el.getAttribute('type') || '').toLowerCase();
      if (type && ['text', 'search', 'url', 'email', 'tel'].indexOf(type) < 0) return false;
    }
    return true;
  });
  const named = inputs.filter((el) => /спросите что-нибудь|ask (?:ai|a question|anything)|what do you want to ask|поиск|search/i.test(nameOf(el)));
  const pool = named.length ? named : inputs;
  pool.sort((left, right) => area(right) - area(left));
  const input = pool[0] || null;
  const send = buttons.filter((el) => visible(el) && !el.disabled && /^(?:отправить|send|submit)$/i.test(nameOf(el))).sort((left, right) => area(right) - area(left))[0] || null;
  const generating = buttons.some((el) => visible(el) && /остановить|stop generating|stop response|прекратить/i.test(nameOf(el)));
  const signIn = buttons.some((el) => visible(el) && /^(?:войти|sign in)$/i.test(nameOf(el)))
    || /(?:вы не вошли в аккаунт|you(?:'re| are) not signed in|sign in to continue)/i.test(text);
  const heads = Array.from(document.querySelectorAll('h3[data-ignore-copy]'));
  const head = heads.length ? heads[heads.length - 1] : null;
  let heading = '';
  let answer = '';
  let complete = false;
  if (head) {
    heading = (head.innerText || head.textContent || '').trim();
    complete = head.getAttribute('data-complete') === 'true';
    const parent = head.parentElement;
    if (parent) {
      answer = Array.from(parent.querySelectorAll('[data-subtree="aimfl"]'))
        .map((el) => (el.innerText || el.textContent || '').trim())
        .filter(Boolean)
        .join('\n');
    }
  }
  return {
    url: location.href,
    title: document.title,
    readyState: document.readyState,
    text: text,
    heading: heading,
    answer: answer,
    complete: complete,
    inputFound: !!input,
    inputTag: input ? input.tagName.toLowerCase() : '',
    inputValue: input ? String(input.value !== undefined ? input.value : (input.innerText || '')) : '',
    sendFound: !!send,
    sendDisabled: send ? !!send.disabled : false,
    generating: generating,
    signIn: signIn
  };
})()`

const focusScript = `(() => {` + inputPicker + `
  if (!__input) return { found: false };
  window.__gooddyInput = __input;
  __input.click();
  __input.focus();
  if (typeof __input.setSelectionRange === 'function') {
    try { __input.setSelectionRange(__input.value.length, __input.value.length); } catch (error) {}
  }
  return {
    found: true,
    tag: __input.tagName.toLowerCase(),
    value: String(__input.value !== undefined ? __input.value : (__input.innerText || ''))
  };
})()`

const clearScript = `(() => {
  const el = window.__gooddyInput;
  if (!el) return false;
  el.focus();
  if ('value' in el) {
    const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    const setter = Object.getOwnPropertyDescriptor(proto, 'value').set;
    setter.call(el, '');
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
  } else {
    el.textContent = '';
    el.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'deleteContentBackward' }));
  }
  return true;
})()`

const clickSendScript = `(() => {` + sendPicker + `
  if (!__send) return { found: false };
  __send.click();
  return { found: true };
})()`

func setValueScript(literal string) string {
	return `(() => {
  const el = window.__gooddyInput;
  if (!el) return false;
  el.focus();
  const text = ` + literal + `;
  if ('value' in el) {
    const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    const setter = Object.getOwnPropertyDescriptor(proto, 'value').set;
    setter.call(el, text);
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
  } else {
    el.textContent = text;
    el.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertText', data: text }));
  }
  return true;
})()`
}
