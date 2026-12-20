// An incremental parser for the text/event-stream wire format (WHATWG HTML, "Server-sent events", 9.2).
// Bytes go in as they arrive, in any split; events come out through onEvent. It decodes UTF-8 across chunk
// boundaries, takes LF, CRLF and a lone CR as line ends (a CR at the end of a chunk is a line end, and an LF
// that starts the next chunk is its other half), strips one BOM at the very start, joins several data lines
// with "\n", ignores comments (`: ping` keepalives) and unknown fields, records `id` (not when it holds a NUL)
// and reports `retry` (digits only).
//
// Sizes are capped, and a cap is fatal for the stream (SSEError, then the parser refuses more input) instead of
// silently cutting data: a line, an event's data, an event name, an id. The server's events are well under
// 200 bytes; the caps only stop a peer from making this tab buffer without end.
//
// Nothing here logs, and nothing keeps the bytes after an event is out.

export class SSEError extends Error {
  constructor(cls, message) {
    super(message ?? `sse: ${cls}`);
    this.name = 'SSEError';
    this.class = cls; // line_too_long | event_too_large | name_too_long | id_too_long
  }
}

export const SSE_LIMITS = Object.freeze({ maxLine: 16 * 1024, maxEventData: 32 * 1024, maxName: 64, maxId: 256 });

export function createSSEParser({ onEvent, onRetry = () => {}, onComment = () => {}, limits = {} } = {}) {
  const lim = { ...SSE_LIMITS, ...limits };
  // ignoreBOM keeps every BOM in the text: the first one is stripped below, a second one stays, as in EventSource
  const dec = new TextDecoder('utf-8', { fatal: false, ignoreBOM: true });
  let partial = ''; // the current line so far (no terminator yet)
  let skipLF = false; // the previous chunk ended with CR: a leading LF belongs to it
  let atStart = true;
  let poisoned = null;
  let name = '';
  let data = [];
  let dataLen = 0;
  let lastId = '';

  const dispatch = () => {
    if (data.length === 0) { name = ''; return; }
    const ev = { name: name || 'message', data: data.join('\n'), id: lastId };
    name = '';
    data = [];
    dataLen = 0;
    onEvent(ev);
  };

  const line = (l) => {
    if (l === '') return dispatch();
    if (l.charCodeAt(0) === 0x3a) return onComment(l.slice(1)); // ':'
    const c = l.indexOf(':');
    const field = c < 0 ? l : l.slice(0, c);
    let value = c < 0 ? '' : l.slice(c + 1);
    if (value.charCodeAt(0) === 0x20) value = value.slice(1);
    if (field === 'event') {
      if (value.length > lim.maxName) throw new SSEError('name_too_long');
      name = value;
    } else if (field === 'data') {
      dataLen += value.length + 1;
      if (dataLen > lim.maxEventData) throw new SSEError('event_too_large');
      data.push(value);
    } else if (field === 'id') {
      if (value.length > lim.maxId) throw new SSEError('id_too_long');
      if (!value.includes('\0')) lastId = value;
    } else if (field === 'retry') {
      if (/^[0-9]{1,9}$/.test(value)) onRetry(parseInt(value, 10));
    }
  };

  function consume(text) {
    let i = 0;
    if (text.length === 0) return; // an empty chunk changes nothing (it must not eat the pending-LF mark)
    if (skipLF) {
      skipLF = false;
      if (text.charCodeAt(0) === 0x0a) i = 1;
    }
    for (;;) {
      let j = i;
      while (j < text.length) {
        const ch = text.charCodeAt(j);
        if (ch === 0x0a || ch === 0x0d) break;
        j++;
      }
      if (j >= text.length) {
        partial += text.slice(i);
        if (partial.length > lim.maxLine) throw new SSEError('line_too_long');
        return;
      }
      const l = partial + text.slice(i, j);
      partial = '';
      if (l.length > lim.maxLine) throw new SSEError('line_too_long');
      line(l);
      if (text.charCodeAt(j) === 0x0d) {
        if (j + 1 < text.length) j += text.charCodeAt(j + 1) === 0x0a ? 2 : 1;
        else { j++; skipLF = true; }
      } else j++;
      i = j;
    }
  }

  return {
    feed(bytes) {
      if (poisoned) throw poisoned;
      try {
        let text = dec.decode(bytes, { stream: true });
        if (atStart && text.length) {
          atStart = false;
          if (text.charCodeAt(0) === 0xfeff) text = text.slice(1);
        }
        consume(text);
      } catch (e) {
        if (e instanceof SSEError) poisoned = e;
        throw e;
      }
    },
    get lastEventId() { return lastId; },
    // reset drops every half-read thing (a new connection starts clean); lastEventId is kept
    reset() { partial = ''; skipLF = false; atStart = true; poisoned = null; name = ''; data = []; dataLen = 0; dec.decode(); },
  };
}
