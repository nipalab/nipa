// A textarea turns every CRLF and lone CR of the value it is given into LF
// (WebKitGTK keeps those of inserted text, the other engines do not). These helpers
// give it the text it will show and put the file's own endings back into what
// the user made of it.

const BREAK = /\r\n|\r|\n/g;

// MAX_EDITS bounds the line matching: past that many added and removed lines
// between two separate edits, the lines in between are paired by position.
const MAX_EDITS = 1000;

// shownText is what a textarea shows for text.
export function shownText(text: string): string {
  return text.replace(BREAK, "\n");
}

const count = (s: string, from: number, to: number) => {
  let n = 0;
  for (let i = s.indexOf("\n", from); i >= 0 && i < to; i = s.indexOf("\n", i + 1)) n++;
  return n;
};

// restoreEndings returns edited, the textarea's version of original, with the
// line endings of original. An untouched line keeps its own, and so does an
// edited one; a new line takes the ending of the line above it (below it at
// the top of the file). A text without any edit comes back byte for byte. The
// lines always come back as edited: a lone CR that would merge with the LF of
// an empty line after it becomes an LF.
export function restoreEndings(original: string, edited: string): string {
  const shown = shownText(original);
  const next = shownText(edited);
  if (next === shown) return original;
  const own = original.match(BREAK) ?? [];

  // One edit, wherever it is, leaves the text before and after it as it was.
  const shorter = Math.min(shown.length, next.length);
  let head = 0;
  while (head < shorter && shown[head] === next[head]) head++;
  let tail = 0;
  while (tail < shorter - head && shown[shown.length - 1 - tail] === next[next.length - 1 - tail]) tail++;
  const above = count(next, 0, head);
  // The line the tail starts in was edited, unless the tail holds all of it.
  const startsLine = (s: string) => tail === s.length || s[s.length - tail - 1] === "\n";
  const tailBreaks = count(next, next.length - tail, next.length);
  const partial = tailBreaks > 0 && !(startsLine(shown) && startsLine(next));
  const below = partial ? tailBreaks - 1 : tailBreaks;

  const before = shown.split("\n");
  const after = next.split("\n");
  const breaks = after.length - 1;
  const endings: (string | undefined)[] = new Array(breaks);
  for (let i = 0; i < above; i++) endings[i] = own[i];
  for (let i = 1; i <= below; i++) endings[breaks - i] = own[own.length - i];

  // Match the lines between the first edit and the last one.
  const a = before.slice(above, own.length - below);
  const b = after.slice(above, breaks - below);
  let i = 0;
  let j = 0;
  const matched = matchLines(a, b);
  // The two last lines share their end; unless one has another match, they
  // are the same line.
  const [lastA, lastB] = matched.at(-1) ?? [-1, -1];
  if (partial && lastA < a.length - 1 && lastB < b.length - 1) matched.push([a.length - 1, b.length - 1]);
  for (const [x, y] of [...matched, [a.length, b.length]]) {
    for (; j < y; i++, j++) if (i < x) endings[above + j] = own[above + i];
    if (y < b.length) endings[above + y] = own[above + x];
    i = x + 1;
    j = y + 1;
  }

  fillNew(endings, own);
  // A lone CR right before an empty line's LF would read as one CRLF and lose
  // a line. Only an edit brings them together; the CR gives way to that LF,
  // from the bottom up as the line above may then meet the new one.
  for (let n = breaks - 2; n >= 0; n--) {
    if (endings[n] === "\r" && after[n + 1] === "" && endings[n + 1] === "\n") endings[n] = "\n";
  }
  let out = "";
  for (let n = 0; n < breaks; n++) out += after[n] + endings[n];
  return out + after[breaks];
}

// fillNew gives the new lines the ending of a neighbour. A lone CR is content
// to Nipa, so it is only copied in a file that has no other line break.
function fillNew(endings: (string | undefined)[], own: string[]) {
  const usable = (e: string | undefined) => e === "\n" || e === "\r\n";
  let last = endings.find(usable) ?? own.find(usable) ?? own[0] ?? "\n";
  for (let i = 0; i < endings.length; i++) {
    if (endings[i] === undefined) endings[i] = last;
    else if (usable(endings[i])) last = endings[i]!;
  }
}

// matchLines pairs the equal lines of a and b in order, as many as possible
// (Myers' greedy diff); none when they are more than MAX_EDITS apart.
function matchLines(a: string[], b: string[]): [number, number][] {
  if (a.length === 0 || b.length === 0) return [];
  const limit = Math.min(MAX_EDITS, a.length + b.length);
  const reach = new Int32Array(2 * limit + 3);
  const at = limit + 1;
  const steps: Int32Array[] = [];
  for (let d = 0; d <= limit; d++) {
    steps.push(reach.slice(at - d - 1, at + d + 2));
    for (let k = -d; k <= d; k += 2) {
      let x = k === -d || (k !== d && reach[at + k - 1] < reach[at + k + 1]) ? reach[at + k + 1] : reach[at + k - 1] + 1;
      while (x < a.length && x - k < b.length && a[x] === b[x - k]) x++;
      reach[at + k] = x;
      if (x >= a.length && x - k >= b.length) return walkBack(steps, a.length, b.length);
    }
  }
  return [];
}

function walkBack(steps: Int32Array[], x: number, y: number): [number, number][] {
  const pairs: [number, number][] = [];
  for (let d = steps.length - 1; d >= 0; d--) {
    const reach = (k: number) => steps[d][k + d + 1];
    const k = x - y;
    const down = k === -d || (k !== d && reach(k - 1) < reach(k + 1));
    const fromX = d === 0 ? 0 : down ? reach(k + 1) : reach(k - 1);
    const fromY = d === 0 ? 0 : fromX - (down ? k + 1 : k - 1);
    while (x > fromX && y > fromY) pairs.push([--x, --y]);
    x = fromX;
    y = fromY;
  }
  return pairs.reverse();
}
