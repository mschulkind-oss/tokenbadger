// Pure-JS, QuickJS-safe streaming RFC 1951 (DEFLATE) / RFC 1952 (gzip) / RFC 1950 (zlib)
// decompressor for pack/yeet-tap. Zero external imports, zero Buffer/URL usage.

const LEN_BASE = [
  3, 4, 5, 6, 7, 8, 9, 10, 11, 13, 15, 17, 19, 23, 27, 31,
  35, 43, 51, 59, 67, 83, 99, 115, 131, 163, 195, 227, 258,
];
const LEN_EXTRA = [
  0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 2, 2,
  3, 3, 3, 3, 4, 4, 4, 4, 5, 5, 5, 5, 0,
];
const DIST_BASE = [
  1, 2, 3, 4, 5, 7, 9, 13, 17, 25, 33, 49, 65, 97, 129, 193,
  257, 385, 513, 769, 1025, 1537, 2049, 3073, 4097, 6145, 8193, 12289, 16385, 24577,
];
const DIST_EXTRA = [
  0, 0, 0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6,
  7, 7, 8, 8, 9, 9, 10, 10, 11, 11, 12, 12, 13, 13,
];
const CODE_LEN_ORDER = [
  16, 17, 18, 0, 8, 7, 9, 6, 10, 5, 11, 4, 12, 3, 13, 2, 14, 1, 15,
];

function buildHuffman(lengths) {
  let maxBits = 0;
  const blCount = new Int32Array(16);
  for (let i = 0; i < lengths.length; i++) {
    const len = lengths[i];
    if (len > 0) {
      if (len > 15) return null;
      blCount[len]++;
      if (len > maxBits) maxBits = len;
    }
  }
  if (maxBits === 0) {
    return { maxBits: 1, table: new Int32Array(2) };
  }
  const nextCode = new Int32Array(16);
  let code = 0;
  for (let bits = 1; bits <= maxBits; bits++) {
    code = (code + blCount[bits - 1]) << 1;
    nextCode[bits] = code;
  }
  const size = 1 << maxBits;
  const table = new Int32Array(size);
  table.fill(-1);
  for (let sym = 0; sym < lengths.length; sym++) {
    const len = lengths[sym];
    if (len === 0) continue;
    const c = nextCode[len]++;
    // Reverse bits of c (len bits) for LSB-first lookup.
    let rev = 0;
    for (let b = 0; b < len; b++) {
      rev = (rev << 1) | ((c >>> b) & 1);
    }
    const entry = (sym << 5) | len;
    const step = 1 << len;
    for (let idx = rev; idx < size; idx += step) {
      table[idx] = entry;
    }
  }
  return { maxBits, table };
}

const FIXED_LIT_LENGTHS = new Uint8Array(288);
for (let i = 0; i <= 143; i++) FIXED_LIT_LENGTHS[i] = 8;
for (let i = 144; i <= 255; i++) FIXED_LIT_LENGTHS[i] = 9;
for (let i = 256; i <= 279; i++) FIXED_LIT_LENGTHS[i] = 7;
for (let i = 280; i <= 287; i++) FIXED_LIT_LENGTHS[i] = 8;
const FIXED_DIST_LENGTHS = new Uint8Array(32);
FIXED_DIST_LENGTHS.fill(5);

const FIXED_LIT_TREE = buildHuffman(FIXED_LIT_LENGTHS);
const FIXED_DIST_TREE = buildHuffman(FIXED_DIST_LENGTHS);

const ST_WRAPPER = 0;
const ST_GZIP_HDR = 1;
const ST_BLOCK_HDR = 2;
const ST_STORED_LEN = 3;
const ST_STORED_DATA = 4;
const ST_DYN_HDR = 5;
const ST_DYN_CLEN = 6;
const ST_DYN_LENS = 7;
const ST_DECODE = 8;
const ST_DECODE_LEN_EXTRA = 9;
const ST_DECODE_DIST = 10;
const ST_DECODE_DIST_EXTRA = 11;
const ST_DONE = 12;
const ST_ERROR = 13;

export class StreamingInflate {
  constructor(mode = "gzip") {
    this.mode = mode; // "gzip" | "deflate" | "raw"
    this.state = mode === "raw" ? ST_BLOCK_HDR : ST_WRAPPER;
    this.buf = new Uint8Array(0);
    this.pos = 0;
    this.bitBuf = 0;
    this.bitCnt = 0;
    this.win = new Uint8Array(32768);
    this.winPos = 0;

    this.bfinal = 0;
    this.storedRem = 0;
    this.hlit = 0;
    this.hdist = 0;
    this.hclen = 0;
    this.clenLengths = null;
    this.clenIdx = 0;
    this.clenTree = null;
    this.allLengths = null;
    this.allIdx = 0;
    this.litTree = null;
    this.distTree = null;
    this.pendingLen = 0;
    this.pendingDist = 0;
    this.pendingExtra = 0;
    this.error = false;
  }

  push(chunk) {
    if (this.state === ST_ERROR || this.state === ST_DONE || !chunk || chunk.length === 0) {
      return new Uint8Array(0);
    }
    // Append chunk to unconsumed buffer.
    const rem = this.buf.length - this.pos;
    const merged = new Uint8Array(rem + chunk.length);
    if (rem > 0) merged.set(this.buf.subarray(this.pos), 0);
    merged.set(chunk, rem);
    this.buf = merged;
    this.pos = 0;

    const out = [];
    this._run(out);

    // Compact consumed input.
    if (this.pos > 0) {
      this.buf = this.pos < this.buf.length ? this.buf.slice(this.pos) : new Uint8Array(0);
      this.pos = 0;
    }
    return out.length > 0 ? Uint8Array.from(out) : new Uint8Array(0);
  }

  _needBits(n) {
    while (this.bitCnt < n) {
      if (this.pos >= this.buf.length) return false;
      this.bitBuf |= this.buf[this.pos++] << this.bitCnt;
      this.bitCnt += 8;
    }
    return true;
  }

  _takeBits(n) {
    const val = this.bitBuf & ((1 << n) - 1);
    this.bitBuf >>>= n;
    this.bitCnt -= n;
    return val;
  }

  _alignByte() {
    const drop = this.bitCnt & 7;
    if (drop > 0) {
      this.bitBuf >>>= drop;
      this.bitCnt -= drop;
    }
  }

  _peekTree(tree) {
    while (this.bitCnt < tree.maxBits && this.pos < this.buf.length) {
      this.bitBuf |= this.buf[this.pos++] << this.bitCnt;
      this.bitCnt += 8;
    }
    if (this.bitCnt === 0) return -1;
    const mask = (1 << tree.maxBits) - 1;
    const entry = tree.table[this.bitBuf & mask];
    if (entry < 0) {
      if (this.bitCnt < tree.maxBits) return -1;
      this.state = ST_ERROR;
      this.error = true;
      return -2;
    }
    const len = entry & 31;
    if (this.bitCnt < len) return -1;
    return entry;
  }

  _emitByte(b, out) {
    out.push(b);
    this.win[this.winPos] = b;
    this.winPos = (this.winPos + 1) & 32767;
  }

  _run(out) {
    while (this.state !== ST_DONE && this.state !== ST_ERROR) {
      if (this.state === ST_WRAPPER) {
        if (this.mode === "gzip") {
          if (this.buf.length - this.pos < 10) return;
          if (this.buf[this.pos] !== 0x1f || this.buf[this.pos + 1] !== 0x8b || this.buf[this.pos + 2] !== 0x08) {
            this.state = ST_ERROR;
            this.error = true;
            return;
          }
          const flg = this.buf[this.pos + 3];
          let p = this.pos + 10;
          if (flg & 0x04) {
            if (p + 2 > this.buf.length) return;
            const xlen = this.buf[p] | (this.buf[p + 1] << 8);
            p += 2 + xlen;
            if (p > this.buf.length) return;
          }
          if (flg & 0x08) {
            while (p < this.buf.length && this.buf[p] !== 0) p++;
            if (p >= this.buf.length) return;
            p++;
          }
          if (flg & 0x10) {
            while (p < this.buf.length && this.buf[p] !== 0) p++;
            if (p >= this.buf.length) return;
            p++;
          }
          if (flg & 0x02) {
            if (p + 2 > this.buf.length) return;
            p += 2;
          }
          this.pos = p;
          this.state = ST_BLOCK_HDR;
        } else {
          // deflate: detect 2-byte RFC 1950 zlib header if valid, else raw RFC 1951.
          if (this.buf.length - this.pos < 2) return;
          const cmf = this.buf[this.pos];
          const flg = this.buf[this.pos + 1];
          if ((cmf & 0x0f) === 8 && ((cmf << 8) | flg) % 31 === 0) {
            const fdict = (flg & 0x20) !== 0;
            const hdrLen = fdict ? 6 : 2;
            if (this.buf.length - this.pos < hdrLen) return;
            this.pos += hdrLen;
          }
          this.state = ST_BLOCK_HDR;
        }
      } else if (this.state === ST_BLOCK_HDR) {
        if (!this._needBits(3)) return;
        this.bfinal = this._takeBits(1);
        const btype = this._takeBits(2);
        if (btype === 0) {
          this._alignByte();
          this.state = ST_STORED_LEN;
        } else if (btype === 1) {
          this.litTree = FIXED_LIT_TREE;
          this.distTree = FIXED_DIST_TREE;
          this.pendingLen = 0;
          this.state = ST_DECODE;
        } else if (btype === 2) {
          this.state = ST_DYN_HDR;
        } else {
          this.state = ST_ERROR;
          this.error = true;
          return;
        }
      } else if (this.state === ST_STORED_LEN) {
        if (!this._needBits(32)) return;
        const len = this._takeBits(16);
        const nlen = this._takeBits(16);
        if ((len ^ 0xffff) !== nlen) {
          this.state = ST_ERROR;
          this.error = true;
          return;
        }
        this.storedRem = len;
        this.state = ST_STORED_DATA;
      } else if (this.state === ST_STORED_DATA) {
        while (this.storedRem > 0 && this.bitCnt >= 8) {
          this._emitByte(this._takeBits(8), out);
          this.storedRem--;
        }
        while (this.storedRem > 0 && this.pos < this.buf.length) {
          this._emitByte(this.buf[this.pos++], out);
          this.storedRem--;
        }
        if (this.storedRem > 0) return;
        this.state = this.bfinal ? ST_DONE : ST_BLOCK_HDR;
      } else if (this.state === ST_DYN_HDR) {
        if (!this._needBits(14)) return;
        this.hlit = this._takeBits(5) + 257;
        this.hdist = this._takeBits(5) + 1;
        this.hclen = this._takeBits(4) + 4;
        this.clenLengths = new Uint8Array(19);
        this.clenIdx = 0;
        this.state = ST_DYN_CLEN;
      } else if (this.state === ST_DYN_CLEN) {
        while (this.clenIdx < this.hclen) {
          if (!this._needBits(3)) return;
          this.clenLengths[CODE_LEN_ORDER[this.clenIdx++]] = this._takeBits(3);
        }
        this.clenTree = buildHuffman(this.clenLengths);
        if (!this.clenTree) {
          this.state = ST_ERROR;
          this.error = true;
          return;
        }
        this.allLengths = new Uint8Array(this.hlit + this.hdist);
        this.allIdx = 0;
        this.state = ST_DYN_LENS;
      } else if (this.state === ST_DYN_LENS) {
        const total = this.hlit + this.hdist;
        while (this.allIdx < total) {
          const entry = this._peekTree(this.clenTree);
          if (entry < 0) return;
          const sym = entry >>> 5;
          const len = entry & 31;
          let extra = 0;
          if (sym === 16) extra = 2;
          else if (sym === 17) extra = 3;
          else if (sym === 18) extra = 7;
          if (!this._needBits(len + extra)) return;
          this._takeBits(len);
          if (sym < 16) {
            this.allLengths[this.allIdx++] = sym;
          } else if (sym === 16) {
            if (this.allIdx === 0) {
              this.state = ST_ERROR;
              this.error = true;
              return;
            }
            const rep = this._takeBits(2) + 3;
            const prev = this.allLengths[this.allIdx - 1];
            for (let i = 0; i < rep && this.allIdx < total; i++) {
              this.allLengths[this.allIdx++] = prev;
            }
          } else if (sym === 17) {
            const rep = this._takeBits(3) + 3;
            this.allIdx = Math.min(total, this.allIdx + rep);
          } else {
            const rep = this._takeBits(7) + 11;
            this.allIdx = Math.min(total, this.allIdx + rep);
          }
        }
        this.litTree = buildHuffman(this.allLengths.subarray(0, this.hlit));
        this.distTree = buildHuffman(this.allLengths.subarray(this.hlit));
        if (!this.litTree || !this.distTree) {
          this.state = ST_ERROR;
          this.error = true;
          return;
        }
        this.pendingLen = 0;
        this.state = ST_DECODE;
      } else if (this.state === ST_DECODE) {
        while (this.state === ST_DECODE) {
          const entry = this._peekTree(this.litTree);
          if (entry < 0) return;
          const sym = entry >>> 5;
          const len = entry & 31;
          if (sym < 256) {
            this._takeBits(len);
            this._emitByte(sym, out);
            continue;
          }
          if (sym === 256) {
            this._takeBits(len);
            this.state = this.bfinal ? ST_DONE : ST_BLOCK_HDR;
            break;
          }
          const li = sym - 257;
          if (li >= LEN_BASE.length) {
            this.state = ST_ERROR;
            this.error = true;
            return;
          }
          this._takeBits(len);
          this.pendingLen = LEN_BASE[li];
          this.pendingExtra = LEN_EXTRA[li];
          this.state = this.pendingExtra > 0 ? ST_DECODE_LEN_EXTRA : ST_DECODE_DIST;
        }
      } else if (this.state === ST_DECODE_LEN_EXTRA) {
        if (!this._needBits(this.pendingExtra)) return;
        this.pendingLen += this._takeBits(this.pendingExtra);
        this.pendingExtra = 0;
        this.state = ST_DECODE_DIST;
      } else if (this.state === ST_DECODE_DIST) {
        const dEntry = this._peekTree(this.distTree);
        if (dEntry < 0) return;
        const dSym = dEntry >>> 5;
        const dLen = dEntry & 31;
        if (dSym >= DIST_BASE.length) {
          this.state = ST_ERROR;
          this.error = true;
          return;
        }
        this._takeBits(dLen);
        this.pendingDist = DIST_BASE[dSym];
        this.pendingExtra = DIST_EXTRA[dSym];
        if (this.pendingExtra > 0) {
          this.state = ST_DECODE_DIST_EXTRA;
        } else {
          let copyLen = this.pendingLen;
          this.pendingLen = 0;
          while (copyLen-- > 0) {
            const b = this.win[(this.winPos - this.pendingDist) & 32767];
            this._emitByte(b, out);
          }
          this.state = ST_DECODE;
        }
      } else if (this.state === ST_DECODE_DIST_EXTRA) {
        if (!this._needBits(this.pendingExtra)) return;
        const dist = this.pendingDist + this._takeBits(this.pendingExtra);
        this.pendingExtra = 0;
        let copyLen = this.pendingLen;
        this.pendingLen = 0;
        while (copyLen-- > 0) {
          const b = this.win[(this.winPos - dist) & 32767];
          this._emitByte(b, out);
        }
        this.state = ST_DECODE;
      }
    }
  }
}
