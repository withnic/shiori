package index

import (
	"reflect"
	"strings"
	"testing"
)

func TestTSParserTableDriven(t *testing.T) {
	tests := []struct {
		name      string
		relPath   string
		src       string
		wantTotal int
		want      []SymbolEntry
	}{
		{
			name:    "functions_async_export_default_and_generator",
			relPath: "src/funcs.ts",
			src: `function plain(a: number): number {
  return a + 1;
}

export async function fetchData(url: string): Promise<string> {
  return url;
}

export default function () {
  return 42;
}

export function* gen(n: number) {
  yield n;
}
`,
			wantTotal: 15,
			want: []SymbolEntry{
				{RelPath: "src/funcs.ts", StartLine: 1, EndLine: 3, TotalLines: 15, Lang: LangTypeScript, Kind: "function", Signature: "function plain(a: number): number"},
				{RelPath: "src/funcs.ts", StartLine: 5, EndLine: 7, TotalLines: 15, Lang: LangTypeScript, Kind: "function", Signature: "export async function fetchData(url: string): Promise<string>"},
				{RelPath: "src/funcs.ts", StartLine: 9, EndLine: 11, TotalLines: 15, Lang: LangTypeScript, Kind: "function", Signature: "export default function ()"},
				{RelPath: "src/funcs.ts", StartLine: 13, EndLine: 15, TotalLines: 15, Lang: LangTypeScript, Kind: "function", Signature: "export function* gen(n: number)"},
			},
		},
		{
			name:    "class_with_methods_constructor_get_set_static_and_fields_excluded",
			relPath: "src/scanner.ts",
			src: `export class TypeScriptScanner {
  private readonly count: number = 0;
  handler = (x: number) => {
    return x * 2;
  };

  constructor(private name: string) {
    this.count = 1;
  }

  public scanSymbols(source: string): string[] {
    return [source];
  }

  get total(): number {
    return this.count;
  }

  set total(v: number) {
    this.count = v;
  }

  static async create<T>(v: T): Promise<TypeScriptScanner> {
    return new TypeScriptScanner(String(v));
  }

  protected override *items() {
    yield this.name;
  }
}
`,
			wantTotal: 30,
			want: []SymbolEntry{
				{RelPath: "src/scanner.ts", StartLine: 1, EndLine: 30, TotalLines: 30, Lang: LangTypeScript, Kind: "class", Signature: "export class TypeScriptScanner"},
				{RelPath: "src/scanner.ts", StartLine: 7, EndLine: 9, TotalLines: 30, Lang: LangTypeScript, Kind: "method", Signature: "constructor(private name: string)"},
				{RelPath: "src/scanner.ts", StartLine: 11, EndLine: 13, TotalLines: 30, Lang: LangTypeScript, Kind: "method", Signature: "public scanSymbols(source: string): string[]"},
				{RelPath: "src/scanner.ts", StartLine: 15, EndLine: 17, TotalLines: 30, Lang: LangTypeScript, Kind: "method", Signature: "get total(): number"},
				{RelPath: "src/scanner.ts", StartLine: 19, EndLine: 21, TotalLines: 30, Lang: LangTypeScript, Kind: "method", Signature: "set total(v: number)"},
				{RelPath: "src/scanner.ts", StartLine: 23, EndLine: 25, TotalLines: 30, Lang: LangTypeScript, Kind: "method", Signature: "static async create<T>(v: T): Promise<TypeScriptScanner>"},
				{RelPath: "src/scanner.ts", StartLine: 27, EndLine: 29, TotalLines: 30, Lang: LangTypeScript, Kind: "method", Signature: "protected override *items()"},
			},
		},
		{
			name:    "interface_enum_and_types_variants",
			relPath: "src/types.ts",
			src: `export interface Item<T extends { id: string }> {
  value: T;
}

export enum Color {
  Red,
  Blue,
}

const enum Direction {
  Up,
  Down,
}

export type InlineObj = {
  a: number;
  b: string;
};

export type OneLineUnion = "a" | "b" | "c";

export type MultiLineUnion =
  | "alpha"
  | "beta"
  | "gamma";

type NoSemiUnion =
  | 1
  | 2

export function afterNoSemi() {
  return 1;
}
`,
			wantTotal: 33,
			want: []SymbolEntry{
				{RelPath: "src/types.ts", StartLine: 1, EndLine: 3, TotalLines: 33, Lang: LangTypeScript, Kind: "interface", Signature: "export interface Item<T extends { id: string }>"},
				{RelPath: "src/types.ts", StartLine: 5, EndLine: 8, TotalLines: 33, Lang: LangTypeScript, Kind: "enum", Signature: "export enum Color"},
				{RelPath: "src/types.ts", StartLine: 10, EndLine: 13, TotalLines: 33, Lang: LangTypeScript, Kind: "enum", Signature: "const enum Direction"},
				{RelPath: "src/types.ts", StartLine: 15, EndLine: 18, TotalLines: 33, Lang: LangTypeScript, Kind: "type", Signature: "export type InlineObj = { a: number; b: string; }"},
				{RelPath: "src/types.ts", StartLine: 20, EndLine: 20, TotalLines: 33, Lang: LangTypeScript, Kind: "type", Signature: `export type OneLineUnion = "a" | "b" | "c"`},
				{RelPath: "src/types.ts", StartLine: 22, EndLine: 25, TotalLines: 33, Lang: LangTypeScript, Kind: "type", Signature: `export type MultiLineUnion = | "alpha" | "beta" | "gamma"`},
				{RelPath: "src/types.ts", StartLine: 27, EndLine: 29, TotalLines: 33, Lang: LangTypeScript, Kind: "type", Signature: "type NoSemiUnion = | 1 | 2"},
				{RelPath: "src/types.ts", StartLine: 31, EndLine: 33, TotalLines: 33, Lang: LangTypeScript, Kind: "function", Signature: "export function afterNoSemi()"},
			},
		},
		{
			name:    "const_arrows_and_function_expressions",
			relPath: "src/arrows.ts",
			src: `export const blockArrow = (a: number, b: number): number => {
  return a + b;
};

export const exprArrow = (a: number) => a * 2;

export const singleParamAsync = async x => {
  return await x;
};

export const parenObjArrow = (a: number) => ({ a: 1 });

const fnExpr = function (x: string) {
  return x.length;
};

const plainConst = 123;
const objConst = { a: 1 };
let letArrow = () => 1;
var varArrow = () => 2;
`,
			wantTotal: 20,
			want: []SymbolEntry{
				{RelPath: "src/arrows.ts", StartLine: 1, EndLine: 3, TotalLines: 20, Lang: LangTypeScript, Kind: "const", Signature: "export const blockArrow = (a: number, b: number): number =>"},
				{RelPath: "src/arrows.ts", StartLine: 5, EndLine: 5, TotalLines: 20, Lang: LangTypeScript, Kind: "const", Signature: "export const exprArrow = (a: number) => a * 2"},
				{RelPath: "src/arrows.ts", StartLine: 7, EndLine: 9, TotalLines: 20, Lang: LangTypeScript, Kind: "const", Signature: "export const singleParamAsync = async x =>"},
				{RelPath: "src/arrows.ts", StartLine: 11, EndLine: 11, TotalLines: 20, Lang: LangTypeScript, Kind: "const", Signature: "export const parenObjArrow = (a: number) => ({ a: 1 })"},
				{RelPath: "src/arrows.ts", StartLine: 13, EndLine: 15, TotalLines: 20, Lang: LangTypeScript, Kind: "const", Signature: "const fnExpr = function (x: string)"},
			},
		},
		{
			name:    "generic_arrow_and_function_with_inline_object_return_type",
			relPath: "src/inline_ret.ts",
			src: `export const run = <T extends Item>(x: T): { ok: boolean } => {
  const inner = { ok: true };
  return inner;
};

function f(): { ok: boolean } {
  return { ok: true };
}

function g(): { a: number } | { b: string } {
  return { a: 1 };
}
`,
			wantTotal: 12,
			want: []SymbolEntry{
				{RelPath: "src/inline_ret.ts", StartLine: 1, EndLine: 4, TotalLines: 12, Lang: LangTypeScript, Kind: "const", Signature: "export const run = <T extends Item>(x: T): { ok: boolean } =>"},
				{RelPath: "src/inline_ret.ts", StartLine: 6, EndLine: 8, TotalLines: 12, Lang: LangTypeScript, Kind: "function", Signature: "function f(): { ok: boolean }"},
				{RelPath: "src/inline_ret.ts", StartLine: 10, EndLine: 12, TotalLines: 12, Lang: LangTypeScript, Kind: "function", Signature: "function g(): { a: number } | { b: string }"},
			},
		},
		{
			name:    "template_literals_comments_strings_regex_and_division",
			relPath: "src/lexical.ts",
			src: `// function fakeInLineComment() {}
/*
  class FakeInBlockComment {
    method() {}
  }
*/
export function lexTest(a: number, b: number, c: number) {
  const s1 = "} function fakeInDouble() {}";
  const s2 = '} class FakeInSingle {}';
  const tpl = ` + "`" + `prefix ${obj.fn({ a: 1 })} function fakeInTemplate() {}` + "`" + `;
  const re1 = /}/g;
  const re2 = /[/]/;
  const div = a / b / c;
  return { s1, s2, tpl, re1, re2, div };
}

export function afterLexTest() {
  return true;
}
`,
			wantTotal: 19,
			want: []SymbolEntry{
				{RelPath: "src/lexical.ts", StartLine: 7, EndLine: 15, TotalLines: 19, Lang: LangTypeScript, Kind: "function", Signature: "export function lexTest(a: number, b: number, c: number)"},
				{RelPath: "src/lexical.ts", StartLine: 17, EndLine: 19, TotalLines: 19, Lang: LangTypeScript, Kind: "function", Signature: "export function afterLexTest()"},
			},
		},
		{
			name:    "tsx_jsx_apostrophe_braces_and_generic_arrow",
			relPath: "src/App.tsx",
			src: `export function Greeting() {
  return <p>Don't {"}"} stop</p>;
}

export const identity = <T,>(x: T) => {
  return x;
};

export const wrapped = <T extends { id: string }>(item: T) => (
  <div className="box'quote">
    <>Don't break {item.id}</>
  </div>
);
`,
			wantTotal: 13,
			want: []SymbolEntry{
				{RelPath: "src/App.tsx", StartLine: 1, EndLine: 3, TotalLines: 13, Lang: LangTypeScript, Kind: "function", Signature: "export function Greeting()"},
				{RelPath: "src/App.tsx", StartLine: 5, EndLine: 7, TotalLines: 13, Lang: LangTypeScript, Kind: "const", Signature: "export const identity = <T,>(x: T) =>"},
				{RelPath: "src/App.tsx", StartLine: 9, EndLine: 13, TotalLines: 13, Lang: LangTypeScript, Kind: "const", Signature: `export const wrapped = <T extends { id: string }>(item: T) => ( <div className="box'quote"> <>Don't break {item.id}</> </div> )`},
			},
		},
		{
			name:    "decorators_on_class_and_method",
			relPath: "src/decorated.ts",
			src: `@Injectable()
@Controller("/api")
export class UserController {
  @Get("/users")
  @Auth("admin")
  public listUsers(): string[] {
    return [];
  }
}
`,
			wantTotal: 9,
			want: []SymbolEntry{
				{RelPath: "src/decorated.ts", StartLine: 1, EndLine: 9, TotalLines: 9, Lang: LangTypeScript, Kind: "class", Signature: "export class UserController"},
				{RelPath: "src/decorated.ts", StartLine: 4, EndLine: 8, TotalLines: 9, Lang: LangTypeScript, Kind: "method", Signature: "public listUsers(): string[]"},
			},
		},
		{
			name:    "overloads_abstract_declare_namespace_excluded",
			relPath: "src/overloads.ts",
			src: `declare function externalFn(x: number): void;

export function parse(x: string): number;
export function parse(x: number): string;
export function parse(x: string | number): number | string {
  return x;
}

export abstract class Base {
  abstract compute(n: number): number;

  format(x: string): string;
  format(x: number): string;
  format(x: string | number): string {
    return String(x);
  }
}

namespace Hidden {
  export function insideNamespace() {
    return 1;
  }
}

export default { a: 1 };
`,
			wantTotal: 25,
			want: []SymbolEntry{
				{RelPath: "src/overloads.ts", StartLine: 5, EndLine: 7, TotalLines: 25, Lang: LangTypeScript, Kind: "function", Signature: "export function parse(x: string | number): number | string"},
				{RelPath: "src/overloads.ts", StartLine: 9, EndLine: 17, TotalLines: 25, Lang: LangTypeScript, Kind: "class", Signature: "export abstract class Base"},
				{RelPath: "src/overloads.ts", StartLine: 14, EndLine: 16, TotalLines: 25, Lang: LangTypeScript, Kind: "method", Signature: "format(x: string | number): string"},
			},
		},
		{
			name:    "typed_const_arrow_reexports_and_ts_angle_assertion",
			relPath: "src/extra.ts",
			src: `export type { Foo } from "./foo";
export { bar } from "./bar";

export const typedArrow: (x: number) => number = (x) => x + 1;

export function angleCast(x: unknown): string {
  const s = <string>x;
  return s;
}

export class EdgeMethods {
  @FieldDec()
  prop = 1;

  get(): number {
    return this.prop;
  }
}
`,
			wantTotal: 18,
			want: []SymbolEntry{
				{RelPath: "src/extra.ts", StartLine: 4, EndLine: 4, TotalLines: 18, Lang: LangTypeScript, Kind: "const", Signature: "export const typedArrow: (x: number) => number = (x) => x + 1"},
				{RelPath: "src/extra.ts", StartLine: 6, EndLine: 9, TotalLines: 18, Lang: LangTypeScript, Kind: "function", Signature: "export function angleCast(x: unknown): string"},
				{RelPath: "src/extra.ts", StartLine: 11, EndLine: 18, TotalLines: 18, Lang: LangTypeScript, Kind: "class", Signature: "export class EdgeMethods"},
				{RelPath: "src/extra.ts", StartLine: 15, EndLine: 17, TotalLines: 18, Lang: LangTypeScript, Kind: "method", Signature: "get(): number"},
			},
		},
		{
			name:    "jsx_in_js_file_uses_js_lang",
			relPath: "web/Card.jsx",
			src: `export function Card() {
  return <section>It's {"}"} fine</section>;
}
`,
			wantTotal: 3,
			want: []SymbolEntry{
				{RelPath: "web/Card.jsx", StartLine: 1, EndLine: 3, TotalLines: 3, Lang: LangJavaScript, Kind: "function", Signature: "export function Card()"},
			},
		},
		{
			name:    "commonjs_module_exports_and_import_module_identifier",
			relPath: "src/cjs.js",
			src: `const foo = 1
module.exports = foo
function bar() {
  return 1
}
`,
			wantTotal: 5,
			want: []SymbolEntry{
				{RelPath: "src/cjs.js", StartLine: 3, EndLine: 5, TotalLines: 5, Lang: LangJavaScript, Kind: "function", Signature: "function bar()"},
			},
		},
		{
			name:    "module_as_identifier_and_real_namespace_module_decls",
			relPath: "src/mod_ident.ts",
			src: `import module from "node:module"

namespace Outer.Inner {
  export function hidden() {
    return 0;
  }
}

declare module "*.svg"

declare module "pkg" {
  export function ambient(): void;
}

export function visible() {
  return module;
}
`,
			wantTotal: 17,
			want: []SymbolEntry{
				{RelPath: "src/mod_ident.ts", StartLine: 15, EndLine: 17, TotalLines: 17, Lang: LangTypeScript, Kind: "function", Signature: "export function visible()"},
			},
		},
		{
			name:    "let_and_var_function_and_class_expressions_excluded",
			relPath: "src/let_var.ts",
			src: `let x = function foo() {
  return 1
}
var y = class Bar {
  m() {}
}
export let z = function baz() {
  return 2
}
export function realFunc() {
  return 3
}
`,
			wantTotal: 12,
			want: []SymbolEntry{
				{RelPath: "src/let_var.ts", StartLine: 10, EndLine: 12, TotalLines: 12, Lang: LangTypeScript, Kind: "function", Signature: "export function realFunc()"},
			},
		},
	}

	p := NewTSParser()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, totalLines := p.Parse(tc.relPath, []byte(tc.src))
			if totalLines != tc.wantTotal {
				t.Fatalf("totalLines = %d, want %d", totalLines, tc.wantTotal)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("entries mismatch:\ngot (%d):\n%#v\nwant (%d):\n%#v", len(got), got, len(tc.want), tc.want)
			}
		})
	}
}

func TestTSParserLanguageByExtension(t *testing.T) {
	src := "export function hello() {\n  return 1;\n}\n"
	cases := []struct {
		path     string
		wantLang Language
	}{
		{"a.ts", LangTypeScript},
		{"a.tsx", LangTypeScript},
		{"a.mts", LangTypeScript},
		{"a.cts", LangTypeScript},
		{"A.MTS", LangTypeScript},
		{"a.js", LangJavaScript},
		{"a.jsx", LangJavaScript},
		{"A.JS", LangJavaScript},
	}

	p := NewTSParser()
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			got, total := p.Parse(tc.path, []byte(src))
			if total != 3 || len(got) != 1 {
				t.Fatalf("Parse(%q) = (%d entries, %d lines), want (1, 3)", tc.path, len(got), total)
			}
			if got[0].Lang != tc.wantLang {
				t.Errorf("Lang = %q, want %q", got[0].Lang, tc.wantLang)
			}
		})
	}
}

func TestTSParserCRLFMatchesLF(t *testing.T) {
	lf := "export class Foo {\n  bar(): number {\n    return 1;\n  }\n}\n\nexport const fn = (x: number) => {\n  return x;\n};\n"
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")

	p := NewTSParser()
	gotLF, linesLF := p.Parse("foo.ts", []byte(lf))
	gotCRLF, linesCRLF := p.Parse("foo.ts", []byte(crlf))

	if linesLF != linesCRLF {
		t.Fatalf("line count mismatch: LF=%d CRLF=%d", linesLF, linesCRLF)
	}
	if !reflect.DeepEqual(gotLF, gotCRLF) {
		t.Fatalf("CRLF entries differ from LF:\nLF:   %+v\nCRLF: %+v", gotLF, gotCRLF)
	}
}

func TestTSParserMalformedAndUnclosedDoesNotPanic(t *testing.T) {
	cases := []struct {
		name string
		path string
		src  string
	}{
		{"empty", "empty.ts", ""},
		{"unclosed_func", "unclosed.ts", "export function broken(x: number) {\n  return x;\n"},
		{"unclosed_class", "unclosed_class.ts", "export class Broken {\n  run() {\n    const s = \"unterminated\n"},
		{"unclosed_template", "unclosed_tpl.ts", "export function f() {\n  const t = `hello ${a + {\n"},
		{"unclosed_jsx", "unclosed.tsx", "export function App() {\n  return <div>Don't close\n"},
		{"unclosed_regex", "unclosed_re.ts", "export function f() {\n  const r = /unclosed\n}\n"},
		{"unclosed_comment", "unclosed_comment.ts", "/* unclosed comment\nexport function f() {}\n"},
	}

	p := NewTSParser()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, totalLines := p.Parse(tc.path, []byte(tc.src))
			for _, e := range got {
				if e.StartLine < 1 || e.StartLine > e.EndLine || e.EndLine > totalLines {
					t.Errorf("invalid line range %+v (totalLines=%d)", e, totalLines)
				}
			}
		})
	}
}
