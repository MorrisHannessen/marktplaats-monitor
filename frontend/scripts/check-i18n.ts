// Fails when a text a user can see is written outside frontend/src/i18n/
// (#29): every such text must come from the Dutch and English dictionaries,
// or one of the languages misses it.
//
// Each file is transpiled by Bun first, which removes the types and turns JSX
// into calls: JSX text becomes `children` strings and attributes become object
// keys. A small lexer then reads the string literals of that output and reports:
//   - JSX text with letters in it (<p>Opslaan</p>)
//   - visible attributes with letters: alt, title, placeholder, label, aria-label
//   - any other string or template text that reads like a sentence (two words
//     or more), unless it is code: className and similar keys, comparisons,
//     switch cases, arguments of calls such as api(), go() or querySelector(),
//     URLs, paths and file names
// Text that isn't copy (product and brand names, demo data in the server's
// form, another app's menu names) can stay with an `// i18n-ignore` comment at
// the end of its line or on the line above, or between `// i18n-ignore-start`
// and `// i18n-ignore-end` lines; say why next to it.
//   bun run check:i18n
import { readdirSync, readFileSync } from 'node:fs';
import { join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = fileURLToPath(new URL('../src/', import.meta.url));
const files = (function walk(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap(entry => {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) return entry.name === 'i18n' ? [] : walk(path);
    return /\.tsx?$/.test(entry.name) ? [path] : [];
  });
})(root);

const letters = /\p{L}{2,}/u;
const sentence = /\p{L}{2,}[\p{L}'’]*[,.:;!?…]*\s+[(“"]?[\p{L}€]/u;
const address = /^(https?:\/\/\S*|\/[\w/?=&.%-]*|[\w.-]+\.(jpe?g|png|svg|webp|gif|woff2))$/;
// aria-label and friends carry text; aria-hidden, aria-labelledby and the like carry flags and ids.
const visibleKeys = /^(alt|title|placeholder|label|aria-label|aria-description|aria-roledescription|aria-valuetext|aria-placeholder)$/;
const codeKeys = /^(className|class|id|key|href|src|d|viewBox|type|role|rel|name|htmlFor|autoComplete|inputMode|method|lang|hrefLang|stroke[\w-]*|fill|points|transform|style|pattern|accept|target|data-[\w-]+|loading|decoding|fetchPriority|crossOrigin)$/;
const codeCalls = /(^|\.)(jsxDEV\w*|jsx\w*|querySelector\w*|closest|getElementById|matches|api|fetch|go|linkTo|pathIn|withPrompt|watchPath|startsWith|endsWith|includes|indexOf|split|replace|replaceAll|test|match|getItem|setItem|removeItem|addEventListener|removeEventListener|dispatchEvent|Event|CustomEvent|URL|URLSearchParams|get|set|has|delete|append|getAttribute|setAttribute|toLocaleString|toLocaleDateString|NumberFormat|DateTimeFormat|RegExp|Error|APIError|FieldError|matchMedia)$/;

// CSS class names kept in a variable: lowercase words, at least one with a hyphen.
const classList = (text: string) => { const words = text.trim().split(/\s+/); return words.some(w => w.includes('-')) && words.every(w => /^[a-z0-9]+(-[a-z0-9]+)*$/.test(w)); };

type Token = { kind: 'string' | 'word' | 'punct'; text: string };
// A bracket being read: the property an array or object is the value of, the
// call a ( belongs to, and in an object the property being read now.
// Findings inside an array wait in held until it closes: an array that is
// mapped or searched holds values, not copy.
type Frame = { open: string; owner?: string; callee?: string; key?: string; held?: Finding[] };

// Splits JavaScript into words, punctuation and string chunks (template text
// between ${…} counts as a string). Comments are dropped.
function tokens(js: string): Token[] {
  const out: Token[] = [];
  const templates: number[] = []; // brace depth at each open ${
  let depth = 0;
  let i = 0;
  const significant = () => { for (let k = out.length - 1; k >= 0; k--) return out[k]; return undefined; };
  const regexAllowed = () => {
    const prev = significant();
    if (!prev) return true;
    if (prev.kind === 'string') return false;
    if (prev.kind === 'word') return /^(return|typeof|case|do|else|in|of|new|delete|void|throw|instanceof|yield|await)$/.test(prev.text);
    return !/^[)\]}]$/.test(prev.text);
  };
  const template = () => { // i is just after ` or }
    let text = '';
    while (i < js.length) {
      const c = js[i];
      if (c === '\\') { text += js.slice(i, i + 2); i += 2; continue; }
      if (c === '`') { i++; out.push({ kind: 'string', text }); return; }
      if (c === '$' && js[i + 1] === '{') { i += 2; out.push({ kind: 'string', text }); out.push({ kind: 'punct', text: '${' }); templates.push(depth); depth++; return; }
      text += c; i++;
    }
  };
  while (i < js.length) {
    const c = js[i];
    if (/\s/.test(c)) { i++; continue; }
    if (c === '/' && js[i + 1] === '/') { while (i < js.length && js[i] !== '\n') i++; continue; }
    if (c === '/' && js[i + 1] === '*') { i = js.indexOf('*/', i + 2) + 2; if (i < 2) break; continue; }
    if (c === '"' || c === "'") {
      let j = i + 1, text = '';
      while (j < js.length && js[j] !== c) { if (js[j] === '\\') { text += js[j + 1]; j += 2; } else text += js[j++]; }
      out.push({ kind: 'string', text }); i = j + 1; continue;
    }
    if (c === '`') { i++; template(); continue; }
    if (c === '}' && templates.length && templates[templates.length - 1] === depth - 1) { templates.pop(); depth--; i++; out.push({ kind: 'punct', text: '}' }); template(); continue; }
    if (c === '/' && regexAllowed()) {
      let j = i + 1, inClass = false;
      while (j < js.length && (inClass || js[j] !== '/')) { if (js[j] === '\\') j++; else if (js[j] === '[') inClass = true; else if (js[j] === ']') inClass = false; j++; }
      j++; while (/[a-z]/i.test(js[j] ?? '')) j++;
      i = j; continue;
    }
    const word = /^[\p{L}_$][\p{L}\p{N}_$]*|^\d[\d._a-zA-Z]*/u.exec(js.slice(i, i + 80));
    if (word) { out.push({ kind: 'word', text: word[0] }); i += word[0].length; continue; }
    const op = /^(===|!==|\.\.\.|\?\?=|==|!=|=>|\?\.|\?\?|&&|\|\||[-+*%&|^<>!=]=?|[()[\]{},;:.?~])/.exec(js.slice(i, i + 4));
    const text = op ? op[0] : c;
    if (text === '{' || text === '(' || text === '[') depth++;
    if (text === '}' || text === ')' || text === ']') depth--;
    out.push({ kind: 'punct', text }); i += text.length;
  }
  return out;
}

type Finding = { file: string; line: number; text: string };
const findings: Finding[] = [];
const transpiler = new Bun.Transpiler({ loader: 'tsx' });

for (const file of files) {
  const source = readFileSync(file, 'utf8');
  const lines = source.split(/\r?\n/);
  const block = new Set<number>();
  for (let at = 0, inside = false; at < lines.length; at++) {
    if (/i18n-ignore-start/.test(lines[at])) inside = true;
    if (inside) block.add(at);
    if (/i18n-ignore-end/.test(lines[at])) inside = false;
  }
  const ignored = (line: number) => block.has(line) || /i18n-ignore(?!-)/.test(lines[line] ?? '') || /(\/\/|\/\*).*i18n-ignore(?!-)/.test(lines[line - 1] ?? '');
  const js = transpiler.transformSync(source, file.endsWith('.tsx') ? 'tsx' : 'ts');
  const list = tokens(js);
  const stack: Frame[] = [];
  // A finding goes to the innermost open array, or straight to the list.
  const hold = (...found: Finding[]) => {
    const array = stack.findLast(frame => frame.open === '[');
    if (array) (array.held ??= []).push(...found); else findings.push(...found);
  };
  // A property key: `{ key:` or `, key:` (not the : of a ternary).
  const keyBefore = (k: number) => list[k - 1]?.text === ':' && (list[k - 2]?.kind === 'word' || list[k - 2]?.kind === 'string') && /^[{,]$/.test(list[k - 3]?.text ?? '') ? list[k - 2].text : undefined;
  const seen = new Map<string, number>();
  // The source line of the nth time a text occurs: the transpiler keeps the order.
  const lineOfNth = (text: string) => {
    const needle = text.trim().slice(0, 40);
    const n = (seen.get(needle) ?? 0) + 1; seen.set(needle, n);
    // Whole words only, so "bot" doesn't match "bottom".
    const escaped = needle.replace(/[.*+?^$()|[\]\\{}]/g, '\\$&');
    const whole = needle === text.trim();
    const pattern = new RegExp('(?<!\\p{L})' + escaped + (whole ? '(?!\\p{L})' : ''), 'gu');
    let count = 0, first = -1;
    for (let at = 0; at < lines.length; at++) {
      const found = lines[at].match(pattern)?.length ?? 0;
      if (!found) continue;
      if (first < 0) first = at;
      count += found;
      if (count >= n) return at;
    }
    return first;
  };
  const calleeBefore = (k: number) => {
    let name = '';
    for (let j = k - 1; j >= 0 && (list[j].kind === 'word' || list[j].text === '.' || list[j].text === '?.'); j--) name = list[j].text + name;
    return name.replaceAll('?.', '.').replace(/\.$/, '') || undefined;
  };
  list.forEach((token, k) => {
    if (token.kind === 'punct') {
      if (token.text === '(' ) stack.push({ open: '(', callee: calleeBefore(k) });
      else if (token.text === '[' || token.text === '{' || token.text === '${') stack.push({ open: token.text, owner: keyBefore(k) ?? stack[stack.length - 1]?.key });
      else if (token.text === ']') {
        const frame = stack.pop();
        const searched = list[k + 1]?.text === '.' && /^(map|filter|includes|find|findIndex|some|every|forEach|indexOf|flatMap)$/.test(list[k + 2]?.text ?? '');
        if (frame?.held && !searched) hold(...frame.held);
      }
      else if (token.text === ')' || token.text === '}') stack.pop();
      else if (token.text === ',' && stack[stack.length - 1]?.open === '{') stack[stack.length - 1].key = undefined;
      else if (token.text === ':' && stack[stack.length - 1]?.open === '{' && keyBefore(k + 1)) stack[stack.length - 1].key = list[k - 1].text;
      return;
    }
    if (token.kind === 'word') return;
    if (!letters.test(token.text) || address.test(token.text.trim())) return;
    const top = stack[stack.length - 1];
    const neighbours = [list[k - 1]?.text, list[k + 1]?.text];
    // The property this text is (part of) the value of, directly or as an item of its array.
    const key = top?.open === '{' ? top.key : top?.open === '[' ? top.owner : undefined;
    let visible: boolean;
    if (neighbours.some(n => n === '===' || n === '!==' || n === '==' || n === '!=') || list[k - 1]?.text === 'case' || list[k + 1]?.text === 'in') visible = false;
    else if (key === 'children' || key && visibleKeys.test(key)) visible = true;
    else if (key && (codeKeys.test(key) || key.startsWith('aria-'))) visible = false;
    else if (top?.open === '(' && top.callee && codeCalls.test(top.callee)) visible = false;
    else visible = sentence.test(token.text) && !classList(token.text);
    if (!visible) return;
    const line = lineOfNth(token.text);
    if (line >= 0 && ignored(line)) return;
    hold({ file: relative(root, file).replaceAll('\\', '/'), line: line + 1, text: token.text.trim().replace(/\s+/g, ' ').slice(0, 90) });
  });
}

if (findings.length) {
  for (const f of findings) console.log(`${f.file}:${f.line || '?'}  ${f.text}`);
  console.log(`\n${findings.length} text${findings.length === 1 ? '' : 's'} outside frontend/src/i18n/. Move them into a dictionary section, or mark a literal that isn't copy with // i18n-ignore.`);
  process.exit(1);
}
console.log(`No visible text outside frontend/src/i18n/ (${files.length} files checked).`);
