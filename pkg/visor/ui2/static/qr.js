// pkg/visor/ui2/static/qr.js c3-vis-core
// QR encoder for the chat page, moved from skychat's old page
// (cmd/apps/skychat/commands/static/index.html before #6640).
//
// Byte mode, error-correction level M, versions 1–10.
//
// Level M (~15% recovery) over L: these codes get scanned off
// screens at angles and under glare, where the extra redundancy is
// the difference between a scan and a retry.
window.ui2QR = (function () {
  // Per version: [total codewords, EC codewords per block,
  // group-1 blocks, group-1 data codewords, group-2 blocks,
  // group-2 data codewords] at level M.
  const SPEC = {
    1:  [26,  10, 1, 16, 0, 0],
    2:  [44,  16, 1, 28, 0, 0],
    3:  [70,  26, 1, 44, 0, 0],
    4:  [100, 18, 2, 32, 0, 0],
    5:  [134, 24, 2, 43, 0, 0],
    6:  [172, 16, 4, 27, 0, 0],
    7:  [196, 18, 4, 31, 0, 0],
    8:  [242, 22, 2, 38, 2, 39],
    9:  [292, 22, 3, 36, 2, 37],
    10: [346, 26, 4, 43, 1, 44],
  };

  // Alignment-pattern centre coordinates per version.
  const ALIGN = {
    1: [], 2: [6, 18], 3: [6, 22], 4: [6, 26], 5: [6, 30],
    6: [6, 34], 7: [6, 22, 38], 8: [6, 24, 42], 9: [6, 26, 46],
    10: [6, 28, 50],
  };

  // Pre-computed BCH(18,6) version information, needed from version 7.
  const VERSION_BITS = { 7: 0x07C94, 8: 0x085BC, 9: 0x09A99, 10: 0x0A4D3 };

  // GF(256) log/antilog tables, primitive polynomial 0x11D.
  const EXP = new Uint8Array(512), LOG = new Uint8Array(256);
  (function initGF() {
    let x = 1;
    for (let i = 0; i < 255; i++) {
      EXP[i] = x;
      LOG[x] = i;
      x <<= 1;
      if (x & 0x100) x ^= 0x11D;
    }
    for (let i = 255; i < 512; i++) EXP[i] = EXP[i - 255];
  })();

  const mul = (a, b) => (a === 0 || b === 0) ? 0 : EXP[LOG[a] + LOG[b]];

  // rsGenerator returns the generator polynomial for n EC codewords.
  function rsGenerator(n) {
    let g = [1];
    for (let i = 0; i < n; i++) {
      const next = new Array(g.length + 1).fill(0);
      for (let j = 0; j < g.length; j++) {
        next[j] ^= g[j];
        next[j + 1] ^= mul(g[j], EXP[i]);
      }
      g = next;
    }
    return g;
  }

  // rsEncode returns the n EC codewords for one data block.
  function rsEncode(data, n) {
    const gen = rsGenerator(n);
    const rem = new Array(n).fill(0);
    for (const byte of data) {
      const factor = byte ^ rem[0];
      rem.shift();
      rem.push(0);
      for (let j = 0; j < n; j++) rem[j] ^= mul(gen[j + 1], factor);
    }
    return rem;
  }

  // byteCapacity is how many payload bytes a version holds: the data
  // codewords, minus the mode indicator (4 bits) and character count
  // (8 bits below version 10, 16 from it), rounded down.
  function byteCapacity(version) {
    const [, ec, b1, d1, b2, d2] = SPEC[version];
    const dataCodewords = b1 * d1 + b2 * d2;
    const overheadBits = 4 + (version >= 10 ? 16 : 8);
    void ec;
    return Math.floor((dataCodewords * 8 - overheadBits) / 8);
  }

  function pickVersion(len) {
    for (let v = 1; v <= 10; v++) if (byteCapacity(v) >= len) return v;
    return 0;
  }

  // buildCodewords produces the interleaved data+EC codeword stream.
  function buildCodewords(bytes, version) {
    const [, ecPerBlock, b1, d1, b2, d2] = SPEC[version];
    const dataCodewords = b1 * d1 + b2 * d2;

    // Bit stream: mode 0100 (byte), length, payload, terminator.
    const bits = [];
    const push = (value, n) => {
      for (let i = n - 1; i >= 0; i--) bits.push((value >> i) & 1);
    };
    push(0b0100, 4);
    push(bytes.length, version >= 10 ? 16 : 8);
    for (const b of bytes) push(b, 8);
    for (let i = 0; i < 4 && bits.length < dataCodewords * 8; i++) bits.push(0);
    while (bits.length % 8 !== 0) bits.push(0);

    const words = [];
    for (let i = 0; i < bits.length; i += 8) {
      let byte = 0;
      for (let j = 0; j < 8; j++) byte = (byte << 1) | bits[i + j];
      words.push(byte);
    }
    // Pad bytes alternate 0xEC / 0x11 per the spec.
    const PAD = [0xEC, 0x11];
    for (let i = 0; words.length < dataCodewords; i++) words.push(PAD[i % 2]);

    // Split into blocks, compute EC per block, then interleave.
    const blocks = [], ecBlocks = [];
    let at = 0;
    for (let i = 0; i < b1; i++) { blocks.push(words.slice(at, at + d1)); at += d1; }
    for (let i = 0; i < b2; i++) { blocks.push(words.slice(at, at + d2)); at += d2; }
    for (const blk of blocks) ecBlocks.push(rsEncode(blk, ecPerBlock));

    const out = [];
    const maxData = Math.max(d1, d2);
    for (let i = 0; i < maxData; i++) {
      for (const blk of blocks) if (i < blk.length) out.push(blk[i]);
    }
    for (let i = 0; i < ecPerBlock; i++) {
      for (const blk of ecBlocks) out.push(blk[i]);
    }
    return out;
  }

  // bchFormat computes the 15-bit format information for a mask.
  // Level M is 0b00, so the 5 data bits are just the mask pattern.
  function bchFormat(mask) {
    const data = (0b00 << 3) | mask;
    let v = data << 10;
    for (let i = 4; i >= 0; i--) {
      if (v & (1 << (i + 10))) v ^= 0x537 << i;
    }
    return ((data << 10) | v) ^ 0x5412;
  }

  // newMatrix lays out everything except the data and format bits,
  // returning the module grid plus a parallel "reserved" grid so the
  // data walk knows which cells it may not use.
  function newMatrix(version) {
    const size = version * 4 + 17;
    const m = [], reserved = [];
    for (let i = 0; i < size; i++) {
      m.push(new Array(size).fill(0));
      reserved.push(new Array(size).fill(false));
    }
    const set = (r, c, v) => { m[r][c] = v; reserved[r][c] = true; };

    // Finder patterns and their separators. A finder is 7x7:
    //
    //   1111111    dark at Chebyshev ring 3 (the outer border)
    //   1000001    light at ring 2
    //   1011101    dark at rings 0 and 1 (the 3x3 core)
    //   1011101
    //   1011101
    //   1000001
    //   1111111
    //
    // Note this is NOT the alignment pattern's rule, which is 5x5 with
    // a single light ring — using that one here produces a filled
    // square that no scanner will lock onto.
    const finder = (r0, c0) => {
      for (let r = -1; r <= 7; r++) {
        for (let c = -1; c <= 7; c++) {
          const r1 = r0 + r, c1 = c0 + c;
          if (r1 < 0 || c1 < 0 || r1 >= size || c1 >= size) continue;
          const ring = Math.max(Math.abs(r - 3), Math.abs(c - 3));
          set(r1, c1, (ring <= 1 || ring === 3) ? 1 : 0);
        }
      }
    };
    finder(0, 0); finder(0, size - 7); finder(size - 7, 0);

    // Timing patterns.
    for (let i = 8; i < size - 8; i++) {
      const v = i % 2 === 0 ? 1 : 0;
      set(6, i, v);
      set(i, 6, v);
    }

    // Alignment patterns, skipping the three finder corners.
    const centres = ALIGN[version];
    for (const r0 of centres) {
      for (const c0 of centres) {
        const nearFinder =
          (r0 === 6 && c0 === 6) ||
          (r0 === 6 && c0 === size - 7) ||
          (r0 === size - 7 && c0 === 6);
        if (nearFinder) continue;
        for (let r = -2; r <= 2; r++) {
          for (let c = -2; c <= 2; c++) {
            const ring = Math.max(Math.abs(r), Math.abs(c));
            set(r0 + r, c0 + c, ring === 1 ? 0 : 1);
          }
        }
      }
    }

    // Dark module, then reserve the format-info cells.
    set(size - 8, 8, 1);
    for (let i = 0; i < 9; i++) {
      if (!reserved[8][i]) set(8, i, 0);
      if (!reserved[i][8]) set(i, 8, 0);
    }
    for (let i = 0; i < 8; i++) {
      if (!reserved[8][size - 1 - i]) set(8, size - 1 - i, 0);
      if (!reserved[size - 1 - i][8]) set(size - 1 - i, 8, 0);
    }

    // Version information (version 7 and up).
    if (version >= 7) {
      const bits = VERSION_BITS[version];
      for (let i = 0; i < 18; i++) {
        const bit = (bits >> i) & 1;
        set(Math.floor(i / 3), size - 11 + (i % 3), bit);
        set(size - 11 + (i % 3), Math.floor(i / 3), bit);
      }
    }
    return { m, reserved, size };
  }

  // placeData walks the standard two-column zigzag from the bottom
  // right, skipping reserved cells.
  function placeData(grid, codewords) {
    const { m, reserved, size } = grid;
    let bit = 0;
    const total = codewords.length * 8;
    const nextBit = () => {
      if (bit >= total) return 0;   // remainder bits are 0
      const v = (codewords[bit >> 3] >> (7 - (bit & 7))) & 1;
      bit++;
      return v;
    };
    let upward = true;
    for (let col = size - 1; col > 0; col -= 2) {
      if (col === 6) col--;   // the vertical timing pattern is not a column
      for (let i = 0; i < size; i++) {
        const row = upward ? size - 1 - i : i;
        for (const c of [col, col - 1]) {
          if (reserved[row][c]) continue;
          m[row][c] = nextBit();
        }
      }
      upward = !upward;
    }
  }

  const MASKS = [
    (r, c) => (r + c) % 2 === 0,
    (r) => r % 2 === 0,
    (r, c) => c % 3 === 0,
    (r, c) => (r + c) % 3 === 0,
    (r, c) => (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0,
    (r, c) => ((r * c) % 2) + ((r * c) % 3) === 0,
    (r, c) => (((r * c) % 2) + ((r * c) % 3)) % 2 === 0,
    (r, c) => (((r + c) % 2) + ((r * c) % 3)) % 2 === 0,
  ];

  // penalty scores a masked grid by the four standard rules. A poor
  // mask still decodes in most readers, but the rules exist to avoid
  // runs and blocks that look like finder patterns — exactly the
  // failure a phone camera hits first.
  function penalty(m, size) {
    let score = 0;

    // Rule 1: runs of five or more same-colour modules in a line.
    const runs = (get) => {
      for (let a = 0; a < size; a++) {
        let run = 1;
        for (let b = 1; b < size; b++) {
          if (get(a, b) === get(a, b - 1)) {
            run++;
          } else {
            if (run >= 5) score += 3 + (run - 5);
            run = 1;
          }
        }
        if (run >= 5) score += 3 + (run - 5);
      }
    };
    runs((r, c) => m[r][c]);
    runs((c, r) => m[r][c]);

    // Rule 2: every 2x2 block of one colour.
    for (let r = 0; r < size - 1; r++) {
      for (let c = 0; c < size - 1; c++) {
        const v = m[r][c];
        if (v === m[r][c + 1] && v === m[r + 1][c] && v === m[r + 1][c + 1]) score += 3;
      }
    }

    // Rule 3: the 1:1:3:1:1 finder-lookalike with four light modules
    // on either side.
    const A = [1, 0, 1, 1, 1, 0, 1, 0, 0, 0, 0];
    const B = [0, 0, 0, 0, 1, 0, 1, 1, 1, 0, 1];
    const matches = (get, a, start) => {
      for (let k = 0; k < 11; k++) {
        if (get(a, start + k) !== A[k]) return false;
      }
      return true;
    };
    const matchesB = (get, a, start) => {
      for (let k = 0; k < 11; k++) {
        if (get(a, start + k) !== B[k]) return false;
      }
      return true;
    };
    for (const get of [(r, c) => m[r][c], (c, r) => m[r][c]]) {
      for (let a = 0; a < size; a++) {
        for (let s = 0; s + 11 <= size; s++) {
          if (matches(get, a, s) || matchesB(get, a, s)) score += 40;
        }
      }
    }

    // Rule 4: deviation of the dark-module proportion from 50%.
    let dark = 0;
    for (let r = 0; r < size; r++) for (let c = 0; c < size; c++) dark += m[r][c];
    const pct = (dark * 100) / (size * size);
    score += Math.floor(Math.abs(pct - 50) / 5) * 10;
    return score;
  }

  // applyFormat writes the 15 format bits into their two copies.
  //
  // The split in copy 2 is 7 bits then 8, not 8 and 7: row size-8 in
  // that column is the always-dark module, which the format must step
  // over. Getting it wrong overwrites the dark module and shifts every
  // remaining bit, which no scanner recovers from.
  function applyFormat(m, size, mask) {
    const bits = bchFormat(mask);
    // Most significant bit first: position 0 of each copy carries bit
    // 14. Placing it LSB-first instead yields a 15-bit value that is
    // not in the format table at all, so a reader finds no valid
    // (level, mask) pair and gives up before it ever looks at the
    // data — which is indistinguishable from a corrupt image.
    const at = (i) => (bits >> (14 - i)) & 1;
    // Copy 1, around the top-left finder.
    for (let i = 0; i <= 5; i++) m[8][i] = at(i);
    m[8][7] = at(6);
    m[8][8] = at(7);
    m[7][8] = at(8);
    for (let i = 9; i <= 14; i++) m[14 - i][8] = at(i);
    // Copy 2: bits 0–6 up the bottom-left column, bits 7–14 along the
    // top-right row.
    for (let i = 0; i <= 6; i++) m[size - 1 - i][8] = at(i);
    for (let i = 7; i <= 14; i++) m[8][size - 15 + i] = at(i);
  }

  // encode returns the finished module grid for text, or null when the
  // text is too long for version 10.
  function encode(text) {
    const bytes = Array.from(new TextEncoder().encode(text));
    const version = pickVersion(bytes.length);
    if (!version) return null;
    const codewords = buildCodewords(bytes, version);

    let best = null, bestScore = Infinity;
    for (let mask = 0; mask < 8; mask++) {
      const grid = newMatrix(version);
      placeData(grid, codewords);
      const { m, reserved, size } = grid;
      for (let r = 0; r < size; r++) {
        for (let c = 0; c < size; c++) {
          if (!reserved[r][c] && MASKS[mask](r, c)) m[r][c] ^= 1;
        }
      }
      applyFormat(m, size, mask);
      const score = penalty(m, size);
      if (score < bestScore) { bestScore = score; best = { m, size }; }
    }
    return best;
  }

  // draw paints a grid onto a canvas with the mandatory 4-module
  // quiet zone. Sized to whole pixels per module so the result stays
  // crisp instead of blurring on a fractional scale.
  function draw(canvas, text) {
    const grid = encode(text);
    const ctx = canvas.getContext('2d');
    if (!grid) {
      ctx.clearRect(0, 0, canvas.width, canvas.height);
      return false;
    }
    const quiet = 4;
    const total = grid.size + quiet * 2;
    const scale = Math.max(2, Math.floor(264 / total));
    canvas.width = canvas.height = total * scale;
    ctx.fillStyle = '#fff';
    ctx.fillRect(0, 0, canvas.width, canvas.height);
    ctx.fillStyle = '#000';
    for (let r = 0; r < grid.size; r++) {
      for (let c = 0; c < grid.size; c++) {
        if (grid.m[r][c]) {
          ctx.fillRect((c + quiet) * scale, (r + quiet) * scale, scale, scale);
        }
      }
    }
    return true;
  }

  return { encode, draw };
})();
