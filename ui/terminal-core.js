// Pure helpers of the dock's terminals: what the server takes from them.

// Text typed or pasted, cut into pieces for the socket. The server refuses input over 32 KiB and closes
// the terminal on a message over 64 KiB. A character takes at most 3 bytes a unit as input, and 6 as JSON
// (a control character), so 8,192 units stay under both. A character of two units is never cut in half.
const PIECE = 8192;
export function inputPieces(text) {
  const pieces = [];
  for (let at = 0; at < text.length;) {
    let end = Math.min(at + PIECE, text.length);
    if (end < text.length && /[\uD800-\uDBFF]/.test(text[end - 1])) end--;
    pieces.push(text.slice(at, end)); at = end;
  }
  return pieces;
}
// The server holds 256 pieces while the program in the terminal reads: a longer paste would lose its end.
export const PASTE_LIMIT = 200 * PIECE;
