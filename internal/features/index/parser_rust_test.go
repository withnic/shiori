package index

import (
	"reflect"
	"strings"
	"testing"
)

func TestRustParserTableDriven(t *testing.T) {
	tests := []struct {
		name      string
		relPath   string
		src       string
		wantTotal int
		want      []SymbolEntry
	}{
		{
			name:    "fn_modifiers_and_variants",
			relPath: "src/funcs.rs",
			src: `fn plain(x: i32) -> i32 {
    x + 1
}

pub async fn execute_plan(plan: &Plan) -> Result<Report, EngineError> {
    Ok(Report::default())
}

pub(crate) const unsafe extern "C" fn low_level(ptr: *const u8) -> usize {
    ptr as usize
}

pub(in crate::engine) fn scoped_helper() {
    fn nested_should_be_ignored() {}
    struct NestedStruct;
}
`,
			wantTotal: 16,
			want: []SymbolEntry{
				{RelPath: "src/funcs.rs", StartLine: 1, EndLine: 3, TotalLines: 16, Lang: LangRust, Kind: "fn", Signature: "fn plain(x: i32) -> i32"},
				{RelPath: "src/funcs.rs", StartLine: 5, EndLine: 7, TotalLines: 16, Lang: LangRust, Kind: "fn", Signature: "pub async fn execute_plan(plan: &Plan) -> Result<Report, EngineError>"},
				{RelPath: "src/funcs.rs", StartLine: 9, EndLine: 11, TotalLines: 16, Lang: LangRust, Kind: "fn", Signature: `pub(crate) const unsafe extern "C" fn low_level(ptr: *const u8) -> usize`},
				{RelPath: "src/funcs.rs", StartLine: 13, EndLine: 16, TotalLines: 16, Lang: LangRust, Kind: "fn", Signature: "pub(in crate::engine) fn scoped_helper()"},
			},
		},
		{
			name:    "struct_enum_trait_mod_type_and_macro_rules",
			relPath: "src/items.rs",
			src: `pub struct Plan {
    pub id: u64,
}

pub struct Pair<T>(pub T, pub T)
where
    T: Copy;

struct Unit;

pub enum Status<E>
where
    E: std::fmt::Display,
{
    Ok,
    Err(E),
}

pub unsafe trait Runner {
    fn run(&self);
    fn default_impl(&self) {
        let _ = 1;
    }
}

pub mod external_mod;

mod inline_mod {
    pub fn inner_in_mod() {}
}

pub type BoxResult<T> = Result<T, Box<dyn std::error::Error>>;

macro_rules! brace_macro {
    ($x:expr) => {
        $x + 1
    };
}

macro_rules! paren_macro (
    ($x:expr) => ($x * 2);
);

macro_rules! bracket_macro [
    ($x:expr) => [$x];
];
`,
			wantTotal: 46,
			want: []SymbolEntry{
				{RelPath: "src/items.rs", StartLine: 1, EndLine: 3, TotalLines: 46, Lang: LangRust, Kind: "struct", Signature: "pub struct Plan"},
				{RelPath: "src/items.rs", StartLine: 5, EndLine: 7, TotalLines: 46, Lang: LangRust, Kind: "struct", Signature: "pub struct Pair<T>(pub T, pub T) where T: Copy"},
				{RelPath: "src/items.rs", StartLine: 9, EndLine: 9, TotalLines: 46, Lang: LangRust, Kind: "struct", Signature: "struct Unit"},
				{RelPath: "src/items.rs", StartLine: 11, EndLine: 17, TotalLines: 46, Lang: LangRust, Kind: "enum", Signature: "pub enum Status<E> where E: std::fmt::Display,"},
				{RelPath: "src/items.rs", StartLine: 19, EndLine: 24, TotalLines: 46, Lang: LangRust, Kind: "trait", Signature: "pub unsafe trait Runner"},
				{RelPath: "src/items.rs", StartLine: 26, EndLine: 26, TotalLines: 46, Lang: LangRust, Kind: "mod", Signature: "pub mod external_mod"},
				{RelPath: "src/items.rs", StartLine: 28, EndLine: 30, TotalLines: 46, Lang: LangRust, Kind: "mod", Signature: "mod inline_mod"},
				{RelPath: "src/items.rs", StartLine: 32, EndLine: 32, TotalLines: 46, Lang: LangRust, Kind: "type", Signature: "pub type BoxResult<T> = Result<T, Box<dyn std::error::Error>>"},
				{RelPath: "src/items.rs", StartLine: 34, EndLine: 38, TotalLines: 46, Lang: LangRust, Kind: "macro", Signature: "macro_rules! brace_macro"},
				{RelPath: "src/items.rs", StartLine: 40, EndLine: 42, TotalLines: 46, Lang: LangRust, Kind: "macro", Signature: "macro_rules! paren_macro"},
				{RelPath: "src/items.rs", StartLine: 44, EndLine: 46, TotalLines: 46, Lang: LangRust, Kind: "macro", Signature: "macro_rules! bracket_macro"},
			},
		},
		{
			name:    "impl_blocks_and_methods_with_attributes_and_where",
			relPath: "src/impls.rs",
			src: `impl Plan {
    const VERSION: u32 = { 1 + 1 };
    type Output = usize;

    #[inline]
    pub fn new(id: u64) -> Self {
        Self { id }
    }

    pub(crate) async unsafe fn run(&mut self) -> usize {
        self.id as usize
    }

    const fn tag() -> &'static str {
        "plan"
    }

    default fn fallback(&self) -> u64 {
        self.id
    }
}

unsafe impl<T> Runner for Box<T>
where
    T: Send + Sync,
{
    fn run(&self) {
        let _ = self;
    }
}
`,
			wantTotal: 30,
			want: []SymbolEntry{
				{RelPath: "src/impls.rs", StartLine: 1, EndLine: 21, TotalLines: 30, Lang: LangRust, Kind: "impl", Signature: "impl Plan"},
				{RelPath: "src/impls.rs", StartLine: 5, EndLine: 8, TotalLines: 30, Lang: LangRust, Kind: "fn", Signature: "pub fn new(id: u64) -> Self"},
				{RelPath: "src/impls.rs", StartLine: 10, EndLine: 12, TotalLines: 30, Lang: LangRust, Kind: "fn", Signature: "pub(crate) async unsafe fn run(&mut self) -> usize"},
				{RelPath: "src/impls.rs", StartLine: 14, EndLine: 16, TotalLines: 30, Lang: LangRust, Kind: "fn", Signature: "const fn tag() -> &'static str"},
				{RelPath: "src/impls.rs", StartLine: 18, EndLine: 20, TotalLines: 30, Lang: LangRust, Kind: "fn", Signature: "default fn fallback(&self) -> u64"},
				{RelPath: "src/impls.rs", StartLine: 23, EndLine: 30, TotalLines: 30, Lang: LangRust, Kind: "impl", Signature: "unsafe impl<T> Runner for Box<T> where T: Send + Sync,"},
				{RelPath: "src/impls.rs", StartLine: 27, EndLine: 29, TotalLines: 30, Lang: LangRust, Kind: "fn", Signature: "fn run(&self)"},
			},
		},
		{
			name:    "outer_and_inner_attributes_with_doc_comments",
			relPath: "src/attrs.rs",
			src: `#![allow(dead_code)]
#![cfg_attr(not(test), deny(warnings))]

#[derive(Debug, Clone)]
/// Doc comment between attributes
#[allow(missing_docs)]
/* block comment */
pub struct Config {
    name: String,
}

#[allow(dead_code)]
const IGNORED_CONST: i32 = 42;

#[cfg(test)]
#[allow(unused)]
mod tests {
    fn helper() {}
}

#[macro_export]
macro_rules! exported {
    () => {};
}
`,
			wantTotal: 24,
			want: []SymbolEntry{
				{RelPath: "src/attrs.rs", StartLine: 4, EndLine: 10, TotalLines: 24, Lang: LangRust, Kind: "struct", Signature: "pub struct Config"},
				{RelPath: "src/attrs.rs", StartLine: 15, EndLine: 19, TotalLines: 24, Lang: LangRust, Kind: "mod", Signature: "mod tests"},
				{RelPath: "src/attrs.rs", StartLine: 21, EndLine: 24, TotalLines: 24, Lang: LangRust, Kind: "macro", Signature: "macro_rules! exported"},
			},
		},
		{
			name:    "excluded_top_level_items",
			relPath: "src/excluded.rs",
			src: `use std::collections::{HashMap, HashSet};

pub const LIMIT: usize = 100;
pub static GLOBAL: &str = "hi";

pub union RawValue {
    i: i64,
    f: f64,
}

extern "C" {
    fn c_external(x: i32) -> i32;
}

unsafe extern "C" {
    fn unsafe_c_external();
}

pub fn real_fn() -> usize {
    LIMIT
}
`,
			wantTotal: 21,
			want: []SymbolEntry{
				{RelPath: "src/excluded.rs", StartLine: 19, EndLine: 21, TotalLines: 21, Lang: LangRust, Kind: "fn", Signature: "pub fn real_fn() -> usize"},
			},
		},
		{
			name:    "raw_strings_nested_comments_lifetimes_char_literals_and_raw_idents",
			relPath: "src/lex_edge.rs",
			src: `/* outer /* inner } */ still comment */
pub fn borrow<'a>(s: &'a str) -> &'a str {
    let raw1 = r#"fn fake() { }"#;
    let raw2 = r##" "# } "##;
    let braw = br#" } "#;
    let bstr = b" } \" ";
    let c1 = '{';
    let c2 = '}';
    let c3 = '\'';
    let c4 = '\u{1F600}';
    let c5 = 'あ';
    let b1 = b'{';
    let b2 = b'\'';
    let r#type = 1;
    'outer: loop {
        break 'outer;
    }
    let _ = (raw1, raw2, braw, bstr, c1, c2, c3, c4, c5, b1, b2, r#type);
    s
}

pub fn r#match<'a>(x: &'a str) -> &'static str {
    let _ = x;
    "ok"
}
`,
			wantTotal: 25,
			want: []SymbolEntry{
				{RelPath: "src/lex_edge.rs", StartLine: 2, EndLine: 20, TotalLines: 25, Lang: LangRust, Kind: "fn", Signature: "pub fn borrow<'a>(s: &'a str) -> &'a str"},
				{RelPath: "src/lex_edge.rs", StartLine: 22, EndLine: 25, TotalLines: 25, Lang: LangRust, Kind: "fn", Signature: "pub fn r#match<'a>(x: &'a str) -> &'static str"},
			},
		},
		{
			name:    "multiline_where_clauses_fn_and_impl",
			relPath: "src/where_clause.rs",
			src: `pub fn transform<T, U>(input: T) -> Result<U, String>
where
    T: Into<String> + Clone,
    U: From<String>,
{
    Ok(U::from(input.into()))
}

impl<K, V> Store<K, V>
where
    K: Eq + std::hash::Hash,
    V: Default,
{
    pub fn get_or_default(&mut self, key: K) -> &V
    where
        K: Clone,
    {
        self.inner.entry(key).or_default()
    }
}
`,
			wantTotal: 20,
			want: []SymbolEntry{
				{RelPath: "src/where_clause.rs", StartLine: 1, EndLine: 7, TotalLines: 20, Lang: LangRust, Kind: "fn", Signature: "pub fn transform<T, U>(input: T) -> Result<U, String> where T: Into<String> + Clone, U: From<String>,"},
				{RelPath: "src/where_clause.rs", StartLine: 9, EndLine: 20, TotalLines: 20, Lang: LangRust, Kind: "impl", Signature: "impl<K, V> Store<K, V> where K: Eq + std::hash::Hash, V: Default,"},
				{RelPath: "src/where_clause.rs", StartLine: 14, EndLine: 19, TotalLines: 20, Lang: LangRust, Kind: "fn", Signature: "pub fn get_or_default(&mut self, key: K) -> &V where K: Clone,"},
			},
		},
	}

	p := NewRustParser()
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

func TestRustParserCRLFMatchesLF(t *testing.T) {
	lf := "#![allow(dead_code)]\n\n#[derive(Debug)]\npub struct Item {\n    id: u32,\n}\n\nimpl Item {\n    #[inline]\n    pub fn id(&self) -> u32 {\n        self.id\n    }\n}\n"
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")

	p := NewRustParser()
	gotLF, linesLF := p.Parse("src/item.rs", []byte(lf))
	gotCRLF, linesCRLF := p.Parse("src/item.rs", []byte(crlf))

	if linesLF != linesCRLF {
		t.Fatalf("line count mismatch: LF=%d CRLF=%d", linesLF, linesCRLF)
	}
	if !reflect.DeepEqual(gotLF, gotCRLF) {
		t.Fatalf("CRLF entries differ from LF:\nLF:   %#v\nCRLF: %#v", gotLF, gotCRLF)
	}
	if len(gotLF) != 3 {
		t.Fatalf("expected 3 entries, got %d: %#v", len(gotLF), gotLF)
	}
}

func TestRustParserMalformedAndUnclosedInputsDoNotPanic(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{"empty", ""},
		{"unclosed_fn_brace", "pub fn broken() {\n    let x = 1;\n"},
		{"unclosed_impl_brace", "impl Broken {\n    pub fn ok() {\n        1\n    }\n    pub fn unclosed() {\n"},
		{"unclosed_nested_comment", "/* outer /* inner */\npub fn after() {}\n"},
		{"unclosed_raw_string", "pub fn f() {\n    let s = r##\"unclosed\n}\n"},
		{"unclosed_char_escape", "pub fn f() {\n    let c = '\\\n}\n"},
		{"unclosed_attribute", "#[derive(Debug\npub struct S;\n"},
		{"dangling_modifiers", "pub const async unsafe extern \"C\" "},
		{"unclosed_macro_paren", "macro_rules! broken (\n    ($x:expr) => ($x)\n"},
	}

	p := NewRustParser()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entries, totalLines := p.Parse("src/broken.rs", []byte(tc.src))
			if tc.src == "" {
				if len(entries) != 0 || totalLines != 0 {
					t.Fatalf("empty input: got (%v, %d), want (nil, 0)", entries, totalLines)
				}
				return
			}
			for _, e := range entries {
				if e.StartLine < 1 || e.StartLine > e.EndLine || e.EndLine > totalLines {
					t.Errorf("invalid line range %d-%d (%dL) in %+v", e.StartLine, e.EndLine, totalLines, e)
				}
				if e.TotalLines != totalLines {
					t.Errorf("TotalLines = %d, want %d in %+v", e.TotalLines, totalLines, e)
				}
			}
		})
	}
}
