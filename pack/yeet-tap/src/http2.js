// Pure-JS HTTP/2 frame + HPACK (RFC 9113 / RFC 7541) decoder.
// Zero yeet:* imports, zero Node-specific globals, zero external dependencies.

const textDecoder = new TextDecoder("utf-8", { fatal: false });
const textEncoder = new TextEncoder();

// "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n" (24 bytes)
export const HTTP2_PREFACE = new Uint8Array([
  0x50, 0x52, 0x49, 0x20, 0x2a, 0x20, 0x48, 0x54,
  0x54, 0x50, 0x2f, 0x32, 0x2e, 0x30, 0x0d, 0x0a,
  0x0d, 0x0a, 0x53, 0x4d, 0x0d, 0x0a, 0x0d, 0x0a,
]);

export const FRAME_DATA = 0x0;
export const FRAME_HEADERS = 0x1;
export const FRAME_PRIORITY = 0x2;
export const FRAME_RST_STREAM = 0x3;
export const FRAME_SETTINGS = 0x4;
export const FRAME_PUSH_PROMISE = 0x5;
export const FRAME_PING = 0x6;
export const FRAME_GOAWAY = 0x7;
export const FRAME_WINDOW_UPDATE = 0x8;
export const FRAME_CONTINUATION = 0x9;

export const FLAG_END_STREAM = 0x01;
export const FLAG_END_HEADERS = 0x04;
export const FLAG_PADDED = 0x08;
export const FLAG_PRIORITY = 0x20;

export const DEFAULT_MAX_FRAME_SIZE = 16384;
export const DEFAULT_HEADER_TABLE_SIZE = 4096;
export const MAX_ALLOWED_HEADER_TABLE_SIZE = 65536;

export function isHttp2PrefacePrefix(bytes) {
  if (!(bytes instanceof Uint8Array)) return false;
  const len = Math.min(bytes.length, HTTP2_PREFACE.length);
  for (let i = 0; i < len; i++) {
    if (bytes[i] !== HTTP2_PREFACE[i]) return false;
  }
  return true;
}

export function startsWithHttp2Preface(bytes) {
  return bytes instanceof Uint8Array && bytes.length >= HTTP2_PREFACE.length && isHttp2PrefacePrefix(bytes);
}

export function looksLikeHttp2Frame(bytes) {
  if (!(bytes instanceof Uint8Array) || bytes.length < 9) return false;
  const length = (bytes[0] << 16) | (bytes[1] << 8) | bytes[2];
  const type = bytes[3];
  if (type > FRAME_CONTINUATION) return false;
  if ((bytes[5] & 0x80) !== 0) return false;
  const streamId =
    (((bytes[5] & 0x7f) << 24) | (bytes[6] << 16) | (bytes[7] << 8) | bytes[8]) >>> 0;
  switch (type) {
    case FRAME_DATA:
      return streamId > 0 && length <= 1048576;
    case FRAME_HEADERS:
    case FRAME_CONTINUATION:
    case FRAME_PUSH_PROMISE:
      return streamId > 0 && length <= 65536;
    case FRAME_PRIORITY:
      return streamId > 0 && length === 5;
    case FRAME_RST_STREAM:
      return streamId > 0 && length === 4;
    case FRAME_SETTINGS:
      return streamId === 0 && length % 6 === 0 && length <= 60;
    case FRAME_PING:
      return streamId === 0 && length === 8;
    case FRAME_GOAWAY:
      return streamId === 0 && length >= 8 && length <= 4096;
    case FRAME_WINDOW_UPDATE:
      return length === 4;
    default:
      return false;
  }
}

// RFC 7541 Appendix A: Static Table Definition (1-indexed; index 0 unused).
const STATIC_TABLE = [
  null,
  [":authority", ""],
  [":method", "GET"],
  [":method", "POST"],
  [":path", "/"],
  [":path", "/index.html"],
  [":scheme", "http"],
  [":scheme", "https"],
  [":status", "200"],
  [":status", "204"],
  [":status", "206"],
  [":status", "304"],
  [":status", "400"],
  [":status", "404"],
  [":status", "500"],
  ["accept-charset", ""],
  ["accept-encoding", "gzip, deflate"],
  ["accept-language", ""],
  ["accept-ranges", ""],
  ["accept", ""],
  ["access-control-allow-origin", ""],
  ["age", ""],
  ["allow", ""],
  ["authorization", ""],
  ["cache-control", ""],
  ["content-disposition", ""],
  ["content-encoding", ""],
  ["content-language", ""],
  ["content-length", ""],
  ["content-location", ""],
  ["content-range", ""],
  ["content-type", ""],
  ["cookie", ""],
  ["date", ""],
  ["etag", ""],
  ["expect", ""],
  ["expires", ""],
  ["from", ""],
  ["host", ""],
  ["if-match", ""],
  ["if-modified-since", ""],
  ["if-none-match", ""],
  ["if-range", ""],
  ["if-unmodified-since", ""],
  ["last-modified", ""],
  ["link", ""],
  ["location", ""],
  ["max-forwards", ""],
  ["proxy-authenticate", ""],
  ["proxy-authorization", ""],
  ["range", ""],
  ["referer", ""],
  ["refresh", ""],
  ["retry-after", ""],
  ["server", ""],
  ["set-cookie", ""],
  ["strict-transport-security", ""],
  ["transfer-encoding", ""],
  ["user-agent", ""],
  ["vary", ""],
  ["via", ""],
  ["www-authenticate", ""],
];

// RFC 7541 Appendix B: Huffman Code Table [code, bitLength] for symbols 0..256 (256 = EOS).
const HUFFMAN_CODES = [
  [0x1ff8, 13], [0x7fffd8, 23], [0xfffffe2, 28], [0xfffffe3, 28],
  [0xfffffe4, 28], [0xfffffe5, 28], [0xfffffe6, 28], [0xfffffe7, 28],
  [0xfffffe8, 28], [0xffffea, 24], [0x3ffffffc, 30], [0xfffffe9, 28],
  [0xfffffea, 28], [0x3ffffffd, 30], [0xfffffeb, 28], [0xfffffec, 28],
  [0xfffffed, 28], [0xfffffee, 28], [0xfffffef, 28], [0xffffff0, 28],
  [0xffffff1, 28], [0xffffff2, 28], [0x3ffffffe, 30], [0xffffff3, 28],
  [0xffffff4, 28], [0xffffff5, 28], [0xffffff6, 28], [0xffffff7, 28],
  [0xffffff8, 28], [0xffffff9, 28], [0xffffffa, 28], [0xffffffb, 28],
  [0x14, 6], [0x3f8, 10], [0x3f9, 10], [0xffa, 12],
  [0x1ff9, 13], [0x15, 6], [0xf8, 8], [0x7fa, 11],
  [0x3fa, 10], [0x3fb, 10], [0xf9, 8], [0x7fb, 11],
  [0xfa, 8], [0x16, 6], [0x17, 6], [0x18, 6],
  [0x0, 5], [0x1, 5], [0x2, 5], [0x19, 6],
  [0x1a, 6], [0x1b, 6], [0x1c, 6], [0x1d, 6],
  [0x1e, 6], [0x1f, 6], [0x5c, 7], [0xfb, 8],
  [0x7ffc, 15], [0x20, 6], [0xffb, 12], [0x3fc, 10],
  [0x1ffa, 13], [0x21, 6], [0x5d, 7], [0x5e, 7],
  [0x5f, 7], [0x60, 7], [0x61, 7], [0x62, 7],
  [0x63, 7], [0x64, 7], [0x65, 7], [0x66, 7],
  [0x67, 7], [0x68, 7], [0x69, 7], [0x6a, 7],
  [0x6b, 7], [0x6c, 7], [0x6d, 7], [0x6e, 7],
  [0x6f, 7], [0x70, 7], [0x71, 7], [0x72, 7],
  [0xfc, 8], [0x73, 7], [0xfd, 8], [0x1ffb, 13],
  [0x7fff0, 19], [0x1ffc, 13], [0x3ffc, 14], [0x22, 6],
  [0x7ffd, 15], [0x3, 5], [0x23, 6], [0x4, 5],
  [0x24, 6], [0x5, 5], [0x25, 6], [0x26, 6],
  [0x27, 6], [0x6, 5], [0x74, 7], [0x75, 7],
  [0x28, 6], [0x29, 6], [0x2a, 6], [0x7, 5],
  [0x2b, 6], [0x76, 7], [0x2c, 6], [0x8, 5],
  [0x9, 5], [0x2d, 6], [0x77, 7], [0x78, 7],
  [0x79, 7], [0x7a, 7], [0x7b, 7], [0x7ffe, 15],
  [0x7fc, 11], [0x3ffd, 14], [0x1ffd, 13], [0xffffffc, 28],
  [0xfffe6, 20], [0x3fffd2, 22], [0xfffe7, 20], [0xfffe8, 20],
  [0x3fffd3, 22], [0x3fffd4, 22], [0x3fffd5, 22], [0x7fffd9, 23],
  [0x3fffd6, 22], [0x7fffda, 23], [0x7fffdb, 23], [0x7fffdc, 23],
  [0x7fffdd, 23], [0x7fffde, 23], [0xffffeb, 24], [0x7fffdf, 23],
  [0xffffec, 24], [0xffffed, 24], [0x3fffd7, 22], [0x7fffe0, 23],
  [0xffffee, 24], [0x7fffe1, 23], [0x7fffe2, 23], [0x7fffe3, 23],
  [0x7fffe4, 23], [0x1fffdc, 21], [0x3fffd8, 22], [0x7fffe5, 23],
  [0x3fffd9, 22], [0x7fffe6, 23], [0x7fffe7, 23], [0xffffef, 24],
  [0x3fffda, 22], [0x1fffdd, 21], [0xfffe9, 20], [0x3fffdb, 22],
  [0x3fffdc, 22], [0x7fffe8, 23], [0x7fffe9, 23], [0x1fffde, 21],
  [0x7fffea, 23], [0x3fffdd, 22], [0x3fffde, 22], [0xfffff0, 24],
  [0x1fffdf, 21], [0x3fffdf, 22], [0x7fffeb, 23], [0x7fffec, 23],
  [0x1fffe0, 21], [0x1fffe1, 21], [0x3fffe0, 22], [0x1fffe2, 21],
  [0x7fffed, 23], [0x3fffe1, 22], [0x7fffee, 23], [0x7fffef, 23],
  [0xfffea, 20], [0x3fffe2, 22], [0x3fffe3, 22], [0x3fffe4, 22],
  [0x7ffff0, 23], [0x3fffe5, 22], [0x3fffe6, 22], [0x7ffff1, 23],
  [0x3ffffe0, 26], [0x3ffffe1, 26], [0xfffeb, 20], [0x7fff1, 19],
  [0x3fffe7, 22], [0x7ffff2, 23], [0x3fffe8, 22], [0x1ffffec, 25],
  [0x3ffffe2, 26], [0x3ffffe3, 26], [0x3ffffe4, 26], [0x7ffffde, 27],
  [0x7ffffdf, 27], [0x3ffffe5, 26], [0xfffff1, 24], [0x1ffffed, 25],
  [0x7fff2, 19], [0x1fffe3, 21], [0x3ffffe6, 26], [0x7ffffe0, 27],
  [0x7ffffe1, 27], [0x3ffffe7, 26], [0x7ffffe2, 27], [0xfffff2, 24],
  [0x1fffe4, 21], [0x1fffe5, 21], [0x3ffffe8, 26], [0x3ffffe9, 26],
  [0xffffffd, 28], [0x7ffffe3, 27], [0x7ffffe4, 27], [0x7ffffe5, 27],
  [0xfffec, 20], [0xfffff3, 24], [0xfffed, 20], [0x1fffe6, 21],
  [0x3fffe9, 22], [0x1fffe7, 21], [0x1fffe8, 21], [0x7ffff3, 23],
  [0x3fffea, 22], [0x3fffeb, 22], [0x1ffffee, 25], [0x1ffffef, 25],
  [0xfffff4, 24], [0xfffff5, 24], [0x3ffffea, 26], [0x7ffff4, 23],
  [0x3ffffeb, 26], [0x7ffffe6, 27], [0x3ffffec, 26], [0x3ffffed, 26],
  [0x7ffffe7, 27], [0x7ffffe8, 27], [0x7ffffe9, 27], [0x7ffffea, 27],
  [0x7ffffeb, 27], [0xffffffe, 28], [0x7ffffec, 27], [0x7ffffed, 27],
  [0x7ffffee, 27], [0x7ffffef, 27], [0x7fffff0, 27], [0x3ffffee, 26],
  [0x3fffffff, 30], // EOS (256)
];

// Build flat binary trie for Huffman decoding.
const TRIE_MAX_NODES = 600;
const huffLeft = new Int32Array(TRIE_MAX_NODES).fill(-1);
const huffRight = new Int32Array(TRIE_MAX_NODES).fill(-1);
const huffSym = new Int32Array(TRIE_MAX_NODES).fill(-1);

(function buildHuffmanTrie() {
  let nextNode = 1;
  for (let sym = 0; sym < HUFFMAN_CODES.length; sym++) {
    const [code, bitLen] = HUFFMAN_CODES[sym];
    let node = 0;
    for (let i = bitLen - 1; i >= 0; i--) {
      const bit = (code >>> i) & 1;
      if (bit === 0) {
        if (huffLeft[node] === -1) huffLeft[node] = nextNode++;
        node = huffLeft[node];
      } else {
        if (huffRight[node] === -1) huffRight[node] = nextNode++;
        node = huffRight[node];
      }
    }
    huffSym[node] = sym;
  }
})();

export function decodeHuffman(bytes) {
  const out = [];
  let node = 0;
  for (let i = 0; i < bytes.length; i++) {
    const b = bytes[i];
    for (let bitIdx = 7; bitIdx >= 0; bitIdx--) {
      const bit = (b >>> bitIdx) & 1;
      node = bit === 0 ? huffLeft[node] : huffRight[node];
      if (node === -1) {
        // Malformed Huffman sequence: return best-effort decoded prefix.
        return textDecoder.decode(Uint8Array.from(out));
      }
      const sym = huffSym[node];
      if (sym >= 0) {
        if (sym === 256) {
          // EOS symbol encountered before end; stop decoding.
          return textDecoder.decode(Uint8Array.from(out));
        }
        out.push(sym);
        node = 0;
      }
    }
  }
  return textDecoder.decode(Uint8Array.from(out));
}

export class HpackDecoder {
  constructor(maxTableSize = DEFAULT_HEADER_TABLE_SIZE) {
    this.maxTableSize = maxTableSize;
    this.maxAllowedTableSize = MAX_ALLOWED_HEADER_TABLE_SIZE;
    this.dynamicTable = [];
    this.currentSize = 0;
  }

  _lookup(index) {
    if (index <= 0) return null;
    if (index < STATIC_TABLE.length) {
      return STATIC_TABLE[index];
    }
    const dynIdx = index - STATIC_TABLE.length;
    if (dynIdx < this.dynamicTable.length) {
      const entry = this.dynamicTable[dynIdx];
      return [entry.name, entry.value];
    }
    return null;
  }

  _insert(name, value) {
    const size = textEncoder.encode(name).length + textEncoder.encode(value).length + 32;
    if (size > this.maxTableSize) {
      this.dynamicTable.length = 0;
      this.currentSize = 0;
      return;
    }
    while (this.currentSize + size > this.maxTableSize && this.dynamicTable.length > 0) {
      const evicted = this.dynamicTable.pop();
      this.currentSize -= evicted.size;
    }
    this.dynamicTable.unshift({ name, value, size });
    this.currentSize += size;
  }

  _setMaxTableSize(newMax) {
    const clamped = Math.max(0, Math.min(newMax, this.maxAllowedTableSize));
    this.maxTableSize = clamped;
    while (this.currentSize > this.maxTableSize && this.dynamicTable.length > 0) {
      const evicted = this.dynamicTable.pop();
      this.currentSize -= evicted.size;
    }
  }

  _readInt(bytes, state, prefixBits) {
    if (state.pos >= bytes.length) return -1;
    const mask = (1 << prefixBits) - 1;
    let val = bytes[state.pos++] & mask;
    if (val < mask) return val;

    let m = 1;
    while (state.pos < bytes.length) {
      const b = bytes[state.pos++];
      val += (b & 0x7f) * m;
      if ((b & 0x80) === 0) return val;
      m *= 128;
      if (m > 0x10000000) return -1; // Guard against integer overflow
    }
    return -1;
  }

  _readString(bytes, state) {
    if (state.pos >= bytes.length) return null;
    const huffman = (bytes[state.pos] & 0x80) !== 0;
    const len = this._readInt(bytes, state, 7);
    if (len < 0 || state.pos + len > bytes.length) return null;
    const slice = bytes.subarray(state.pos, state.pos + len);
    state.pos += len;
    return huffman ? decodeHuffman(slice) : textDecoder.decode(slice);
  }

  decode(bytes) {
    if (!(bytes instanceof Uint8Array) || bytes.length === 0) return [];
    const headers = [];
    const state = { pos: 0 };

    while (state.pos < bytes.length) {
      const first = bytes[state.pos];

      if ((first & 0x80) !== 0) {
        // 6.1: Indexed Header Field (1xxxxxxx)
        const idx = this._readInt(bytes, state, 7);
        if (idx <= 0) break;
        const entry = this._lookup(idx);
        if (!entry) continue;
        headers.push([entry[0], entry[1]]);
      } else if ((first & 0xc0) === 0x40) {
        // 6.2.1: Literal Header Field with Incremental Indexing (01xxxxxx)
        const nameIdx = this._readInt(bytes, state, 6);
        if (nameIdx < 0) break;
        let name = null;
        if (nameIdx === 0) {
          name = this._readString(bytes, state);
          if (name === null) break;
        } else {
          const entry = this._lookup(nameIdx);
          if (entry) name = entry[0];
        }
        const value = this._readString(bytes, state);
        if (value === null) break;
        if (name !== null) {
          headers.push([name, value]);
          this._insert(name, value);
        } else {
          // Preserve dynamic-table slot progression even when nameIdx is unknown.
          this._insert("", value);
        }
      } else if ((first & 0xe0) === 0x20) {
        // 6.3: Dynamic Table Size Update (001xxxxx)
        const newSize = this._readInt(bytes, state, 5);
        if (newSize < 0) break;
        this._setMaxTableSize(newSize);
      } else {
        // 6.2.2 / 6.2.3: Literal Header Field without Indexing (0000xxxx) or Never Indexed (0001xxxx)
        const nameIdx = this._readInt(bytes, state, 4);
        if (nameIdx < 0) break;
        let name = null;
        if (nameIdx === 0) {
          name = this._readString(bytes, state);
          if (name === null) break;
        } else {
          const entry = this._lookup(nameIdx);
          if (entry) name = entry[0];
        }
        const value = this._readString(bytes, state);
        if (value === null) break;
        if (name !== null) {
          headers.push([name, value]);
        }
      }
    }

    return headers;
  }
}

export class Http2FrameReader {
  constructor(maxBufferBytes = 256 * 1024, discardIncompleteData = false) {
    this.maxBufferBytes = maxBufferBytes;
    this.discardIncompleteData = discardIncompleteData;
    this.buf = new Uint8Array(0);
    this.truncated = false;
    this.resyncs = 0;
  }

  push(chunk) {
    if (!(chunk instanceof Uint8Array) || chunk.length === 0) return;
    if (this.buf.length + chunk.length > this.maxBufferBytes) {
      this.truncated = true;
      // Avoid unbounded memory growth on corrupted/oversized streams.
      const keep = Math.max(0, this.maxBufferBytes - chunk.length);
      const tail = keep > 0 ? this.buf.subarray(this.buf.length - keep) : new Uint8Array(0);
      const merged = new Uint8Array(tail.length + chunk.length);
      merged.set(tail, 0);
      merged.set(chunk, tail.length);
      this.buf = merged;
      return;
    }
    const merged = new Uint8Array(this.buf.length + chunk.length);
    merged.set(this.buf, 0);
    merged.set(chunk, this.buf.length);
    this.buf = merged;
  }

  _isValidFrameHeader(length, type, streamId) {
    if (type > FRAME_CONTINUATION) return false;
    if (length > 65536 || length > this.maxBufferBytes) return false;
    if (type === FRAME_PRIORITY && (length !== 5 || streamId === 0)) return false;
    if (type === FRAME_RST_STREAM && (length !== 4 || streamId === 0)) return false;
    if (type === FRAME_SETTINGS && (length > 256 || length % 6 !== 0 || streamId !== 0)) return false;
    if (type === FRAME_PING && (length !== 8 || streamId !== 0)) return false;
    if (type === FRAME_WINDOW_UPDATE && length !== 4) return false;
    if (type === FRAME_GOAWAY && (length < 8 || streamId !== 0)) return false;
    if ((type === FRAME_DATA || type === FRAME_HEADERS || type === FRAME_CONTINUATION) && streamId === 0) {
      return false;
    }
    return true;
  }

  _resyncToNextValidFrame() {
    this.resyncs++;
    this.truncated = true;
    const b = this.buf;
    // Scan forward for a plausible RFC 9113 frame header whose complete frame
    // fits in the buffer (or starts a valid HEADERS/DATA frame).
    for (let i = 1; i + 9 <= b.length; i++) {
      const length = (b[i] << 16) | (b[i + 1] << 8) | b[i + 2];
      const type = b[i + 3];
      const reserved = (b[i + 5] & 0x80) !== 0;
      const streamId =
        (((b[i + 5] & 0x7f) << 24) | (b[i + 6] << 16) | (b[i + 7] << 8) | b[i + 8]) >>> 0;
      if (reserved || !this._isValidFrameHeader(length, type, streamId)) continue;
      if (length > DEFAULT_MAX_FRAME_SIZE) continue;
      if (i + 9 + length === b.length) {
        this.buf = b.slice(i);
        return true;
      }
      if (i + 9 + length + 9 <= b.length) {
        const j = i + 9 + length;
        const nLen = (b[j] << 16) | (b[j + 1] << 8) | b[j + 2];
        const nType = b[j + 3];
        const nRes = (b[j + 5] & 0x80) !== 0;
        const nSid =
          (((b[j + 5] & 0x7f) << 24) | (b[j + 6] << 16) | (b[j + 7] << 8) | b[j + 8]) >>> 0;
        if (!nRes && nLen <= DEFAULT_MAX_FRAME_SIZE && this._isValidFrameHeader(nLen, nType, nSid)) {
          this.buf = b.slice(i);
          return true;
        }
      }
    }
    this.buf = new Uint8Array(0);
    return false;
  }

  nextFrame() {
    while (this.buf.length >= 9) {
      const length = (this.buf[0] << 16) | (this.buf[1] << 8) | this.buf[2];
      const type = this.buf[3];
      const flags = this.buf[4];
      const reserved = (this.buf[5] & 0x80) !== 0;
      const streamId =
        (((this.buf[5] & 0x7f) << 24) | (this.buf[6] << 16) | (this.buf[7] << 8) | this.buf[8]) >>> 0;

      if (reserved || !this._isValidFrameHeader(length, type, streamId)) {
        if (!this._resyncToNextValidFrame()) return null;
        continue;
      }

      if (this.buf.length < 9 + length) return null;

      const payload = this.buf.slice(9, 9 + length);
      this.buf = this.buf.slice(9 + length);
      return { length, type, flags, streamId, payload };
    }
    return null;
  }
}

function concatUint8Arrays(chunks) {
  let total = 0;
  for (const c of chunks) total += c.length;
  const out = new Uint8Array(total);
  let off = 0;
  for (const c of chunks) {
    out.set(c, off);
    off += c.length;
  }
  return out;
}

export class Http2Connection {
  constructor(options = {}) {
    const maxBufferBytes = options.maxBufferBytes ?? 256 * 1024;
    this.writeReader = new Http2FrameReader(maxBufferBytes, true);
    this.readReader = new Http2FrameReader(maxBufferBytes, false);
    this.writeHpack = new HpackDecoder();
    this.readHpack = new HpackDecoder();
    this.writeHeaderFrags = new Map(); // streamId -> { chunks: Uint8Array[], endStream: boolean }
    this.readHeaderFrags = new Map(); // streamId -> { chunks: Uint8Array[], endStream: boolean }
  }

  feedWrite(bytes, tsMs) {
    if (
      this.writeReader.buf.length > 0 &&
      looksLikeHttp2Frame(bytes) &&
      bytes[3] !== FRAME_DATA
    ) {
      const b = this.writeReader.buf;
      const pendingType = b.length >= 9 ? b[3] : -1;
      const pendingLen = b.length >= 9 ? (b[0] << 16) | (b[1] << 8) | b[2] : 0;
      const validPendingHeader =
        (pendingType === FRAME_HEADERS || pendingType === FRAME_CONTINUATION) &&
        pendingLen <= DEFAULT_MAX_FRAME_SIZE &&
        b.length < 9 + pendingLen;
      if (!validPendingHeader) {
        this.writeReader.buf = new Uint8Array(0);
      }
    }
    return this._feedSide(bytes, tsMs, true);
  }

  feedRead(bytes, tsMs) {
    return this._feedSide(bytes, tsMs, false);
  }

  _feedSide(bytes, tsMs, isWrite) {
    const reader = isWrite ? this.writeReader : this.readReader;
    const hpack = isWrite ? this.writeHpack : this.readHpack;
    const fragMap = isWrite ? this.writeHeaderFrags : this.readHeaderFrags;

    reader.push(bytes);
    const events = [];
    let frame;

    while ((frame = reader.nextFrame()) !== null) {
      const { type, flags, streamId, payload } = frame;

      if (type === FRAME_HEADERS) {
        let offset = 0;
        let end = payload.length;
        if ((flags & FLAG_PADDED) !== 0) {
          if (payload.length < 1) continue;
          const padLen = payload[0];
          offset += 1;
          end = Math.max(offset, end - padLen);
        }
        if ((flags & FLAG_PRIORITY) !== 0) {
          offset += 5;
        }
        if (offset > end) continue;
        const frag = payload.subarray(offset, end);
        const endStream = (flags & FLAG_END_STREAM) !== 0;
        const endHeaders = (flags & FLAG_END_HEADERS) !== 0;

        if (endHeaders) {
          const headers = hpack.decode(frag);
          events.push({ kind: "headers", streamId, headers, endStream, tsMs });
        } else {
          fragMap.set(streamId, { chunks: [frag], endStream });
        }
      } else if (type === FRAME_CONTINUATION) {
        const pending = fragMap.get(streamId);
        if (!pending) continue;
        pending.chunks.push(payload);
        if ((flags & FLAG_END_HEADERS) !== 0) {
          fragMap.delete(streamId);
          const headers = hpack.decode(concatUint8Arrays(pending.chunks));
          events.push({ kind: "headers", streamId, headers, endStream: pending.endStream, tsMs });
        }
      } else if (type === FRAME_DATA) {
        let offset = 0;
        let end = payload.length;
        if ((flags & FLAG_PADDED) !== 0) {
          if (payload.length < 1) continue;
          const padLen = payload[0];
          offset += 1;
          end = Math.max(offset, end - padLen);
        }
        const endStream = (flags & FLAG_END_STREAM) !== 0;
        if (isWrite) {
          // Request DATA bodies (prompts/messages) are discarded immediately without copying.
          events.push({ kind: "data", streamId, length: Math.max(0, end - offset), endStream, tsMs });
        } else {
          events.push({
            kind: "data",
            streamId,
            payload: payload.subarray(offset, end),
            endStream,
            tsMs,
          });
        }
      } else if (type === FRAME_RST_STREAM) {
        fragMap.delete(streamId);
        events.push({ kind: "rst_stream", streamId, tsMs });
      }
      // SETTINGS, PING, WINDOW_UPDATE, PRIORITY, GOAWAY, PUSH_PROMISE: ignored.
    }

    return events;
  }
}
