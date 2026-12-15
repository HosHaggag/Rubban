// Arguments of a command the user copies and pastes into bash, zsh or PowerShell.
//
// A context name comes from a kubeconfig that may have been imported from someone else, so every value
// is treated as hostile. A token made only of plain characters is written as it is; anything else is
// wrapped in single quotes, which every one of those shells reads literally. A value that single quotes
// cannot hold in all of them (a straight or curly single quote, which PowerShell also reads as a quote;
// a double quote, which Windows PowerShell 5.1 passes on unescaped; a line break, control or invisible
// formatting character) is refused: the copy fails with the reason instead of producing a command that
// could run something else. So is a token that holds a space and ends with a backslash: Windows
// PowerShell 5.1 wraps an argument with a space in double quotes for a native program without doubling
// the backslash before its closing quote, so kubectl would read `\"` as a quote character and take the
// rest of the line into that argument.
//
// Windows PowerShell 5.1 passes an argument to a native program without escaping its double quotes, so
// a JSON argument cannot be copied: kubectl would receive `{spec:{replicas:2}}`, and a value holding
// `" --context=prod "` would become arguments of its own. A patch is written as YAML flow values
// instead (flowYAML), which kubectl also reads and which holds no quote of either kind.

const BARE = /^[A-Za-z0-9_./:=+-]+$/;
const BREAKS = /['‘’‚‛\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/u;

export const shown = value => JSON.stringify(value).replace(/[\p{Cf}\p{Zl}\p{Zp}]/gu, char => `\\u${char.codePointAt(0).toString(16).padStart(4, '0')}`);

// One whole token, `prefix` + `value`: `--context=prod` stays bare, `--context=a b` becomes
// `'--context=a b'`. A token that starts with a dash and holds a dot is quoted too: PowerShell splits
// `-a.b` into two arguments. `what` names the value in the refusal ("context name").
export function shellArg(value, what = 'value', { prefix = '' } = {}) {
  const text = String(value ?? '');
  if (BREAKS.test(text) || text.includes('"')) {
    throw new Error(`Not copied: the ${what} ${shown(text)} contains a quote, line break or control character, so a shell could read part of it as another command.`);
  }
  const token = prefix + text;
  if (/\s/u.test(token) && token.endsWith('\\')) {
    throw new Error(`Not copied: the ${what} ${shown(text)} holds a space and ends with a backslash, which Windows PowerShell 5.1 passes on as a quote, so kubectl would read the rest of the line as part of it.`);
  }
  return BARE.test(token) && !(token.startsWith('-') && token.includes('.')) ? token : `'${token}'`;
}

// A value as a one-line YAML flow mapping without quotes ({spec: {replicas: 2}}), or null when one of
// its strings is not a plain YAML scalar that reads back as the same string: anything but letters,
// digits and _ . / -, a word YAML reads as a boolean or null (yes, off, ~), a number or a date written
// as a string ("2", "2026-12-15"). A quantity such as 384Mi or 500m is plain.
const PLAIN = /^[A-Za-z0-9_/][A-Za-z0-9_./-]*$/;
const NOT_A_STRING = /^(?:y|yes|n|no|true|false|on|off|null)$/i;
const plainString = text => PLAIN.test(text) && !NOT_A_STRING.test(text) && (!/^\d/.test(text) || /^\d+(?:\.\d+)?[A-Za-z]+$/.test(text));
// The first key or value that keeps a value from being written as flowYAML, or undefined.
export function unplainValue(value) {
  if (value === null || typeof value === 'boolean') return undefined;
  if (typeof value === 'number') return Number.isFinite(value) ? undefined : String(value);
  if (typeof value === 'string') return plainString(value) ? undefined : value;
  if (Array.isArray(value)) { for (const item of value) { const bad = unplainValue(item); if (bad !== undefined) return bad; } return undefined; }
  if (typeof value === 'object') {
    for (const [key, item] of Object.entries(value)) {
      if (!plainString(key)) return key;
      const bad = unplainValue(item);
      if (bad !== undefined) return bad;
    }
    return undefined;
  }
  return String(value);
}
export function flowYAML(value) {
  if (unplainValue(value) !== undefined) return null;
  const write = item => (Array.isArray(item) ? `[${item.map(write).join(', ')}]` : item !== null && typeof item === 'object' ? `{${Object.entries(item).map(([key, inner]) => `${key}: ${write(inner)}`).join(', ')}}` : String(item));
  return write(value);
}
