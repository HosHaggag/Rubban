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

// The size of a terminal from what fits in the dock, within what the server accepts (20 to 500 columns, 5
// to 300 rows; it refuses a size outside as a whole). At 12 px, 500 columns are about 3,600 px. The
// terminal itself keeps to it, so that it and the program in it agree on where a line ends.
export function terminalSize(fits) {
  if (!fits || Number.isNaN(fits.cols) || Number.isNaN(fits.rows)) return undefined;
  return { cols: Math.min(500, Math.max(20, fits.cols)), rows: Math.min(300, Math.max(5, fits.rows)) };
}
