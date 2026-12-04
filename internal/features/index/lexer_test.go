package index

import "testing"

func TestLexerBraceTrackingCommentsAndStrings(t *testing.T) {
	src := `{
	// comment with } brace
	/* block comment
	   with } brace */
	const a = "escaped \" } quote \\";
	const b = 'single \' } quote';
	{
		inner();
	}
}
after`

	lex := NewLexer([]byte(src), LexerOptions{
		SingleQuoteStrings: true,
	})
	start, end, ok := lex.SkipBalancedBrace()
	if !ok {
		t.Fatalf("expected balanced brace match")
	}
	if start != 1 || end != 10 {
		t.Fatalf("got lines %d-%d, want 1-10", start, end)
	}
	lex.SkipWhitespace()
	if !lex.HasPrefix("after") {
		t.Fatalf("expected lexer at 'after', got %q", string(lex.Slice(lex.Pos(), lex.Len())))
	}
	if lex.Line() != 11 {
		t.Fatalf("expected line 11 after whitespace, got %d", lex.Line())
	}
}

func TestLexerNestedBlockComments(t *testing.T) {
	src := `{
	/* outer comment
	   /* inner } comment */
	   still in outer } comment
	*/
	x();
}`

	t.Run("nested_enabled", func(t *testing.T) {
		lex := NewLexer([]byte(src), LexerOptions{NestedBlockComments: true})
		start, end, ok := lex.SkipBalancedBrace()
		if !ok || start != 1 || end != 7 {
			t.Fatalf("got (%d, %d, %v), want (1, 7, true)", start, end, ok)
		}
	})

	t.Run("nested_disabled", func(t *testing.T) {
		lex := NewLexer([]byte(src), LexerOptions{NestedBlockComments: false})
		start, end, ok := lex.SkipBalancedBrace()
		// Without nesting, the first */ closes the comment and the } on line 4 closes the outer brace.
		if !ok || start != 1 || end != 4 {
			t.Fatalf("got (%d, %d, %v), want (1, 4, true)", start, end, ok)
		}
	})
}

func TestLexerTemplateLiteralNestedBraces(t *testing.T) {
	src := "{ \n" +
		"const s = `hello }\n" +
		"${ { a: 1, b: `nested } ${ { c: 2 } }` } }\n" +
		"world }`;\n" +
		"return s;\n" +
		"}\n"

	lex := NewLexer([]byte(src), LexerOptions{
		SingleQuoteStrings: true,
		TemplateLiterals:   true,
	})
	start, end, ok := lex.SkipBalancedBrace()
	if !ok {
		t.Fatalf("expected balanced brace match")
	}
	if start != 1 || end != 6 {
		t.Fatalf("got lines %d-%d, want 1-6", start, end)
	}
}

func TestLexerRustRawStringsAndRawIdent(t *testing.T) {
	src := `{
	let s1 = r##" } "#
	"##;
	let s2 = br#" } "#;
	let s3 = r" } ";
	let r#type = 42;
}`

	lex := NewLexer([]byte(src), LexerOptions{
		NestedBlockComments: true,
		RustRawStrings:      true,
	})
	start, end, ok := lex.SkipBalancedBrace()
	if !ok || start != 1 || end != 7 {
		t.Fatalf("got (%d, %d, %v), want (1, 7, true)", start, end, ok)
	}

	// Verify r#type is NOT skipped by SkipRustRawString.
	identLex := NewLexer([]byte("r#type"), LexerOptions{RustRawStrings: true})
	if identLex.SkipRustRawString() {
		t.Fatalf("r#type must not be matched as a raw string")
	}
	if identLex.Pos() != 0 {
		t.Fatalf("lexer position changed on non-match: %d", identLex.Pos())
	}
}

func TestLexerUnclosedConstructsDoNotPanic(t *testing.T) {
	cases := []struct {
		name      string
		src       string
		opts      LexerOptions
		wantStart int
		wantEnd   int
	}{
		{"unclosed_brace_trailing_lf", "{\n  foo();\n", LexerOptions{}, 1, 2},
		{"unclosed_brace_single_line_lf", "{\n", LexerOptions{}, 1, 1},
		{"unclosed_brace_no_trailing_lf", "{\n  foo();", LexerOptions{}, 1, 2},
		{"unclosed_block_comment", "{\n  /* unclosed\n", LexerOptions{NestedBlockComments: true}, 1, 2},
		{"unclosed_double_quote", "{\n  \"unclosed\\", LexerOptions{}, 1, 2},
		{"unclosed_single_quote", "{\n  'unclosed\\", LexerOptions{SingleQuoteStrings: true}, 1, 2},
		{"unclosed_template", "{\n  `unclosed ${ { a: 1", LexerOptions{TemplateLiterals: true}, 1, 2},
		{"unclosed_raw_string", "{\n  r##\" unclosed \"#", LexerOptions{RustRawStrings: true}, 1, 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			totalLines := countNormalizedLines([]byte(tc.src))
			lex := NewLexer([]byte(tc.src), tc.opts)
			start, end, ok := lex.SkipBalancedBrace()
			if ok {
				t.Errorf("expected ok=false for unclosed construct, got ok=true (%d-%d)", start, end)
			}
			if !lex.EOF() {
				t.Errorf("expected lexer at EOF after unclosed construct, pos=%d len=%d", lex.Pos(), lex.Len())
			}
			if start < 1 || end < start || end > totalLines {
				t.Errorf("line range (%d-%d) violates 1 <= start <= end <= totalLines (%d)", start, end, totalLines)
			}
			if start != tc.wantStart || end != tc.wantEnd {
				t.Errorf("got lines (%d-%d), want (%d-%d)", start, end, tc.wantStart, tc.wantEnd)
			}
		})
	}
}

func TestLexerCustomSkipAndSaveRestore(t *testing.T) {
	// Simulate Rust char literal '}' skipped via CustomSkip while keeping lifetime 'a untouched.
	src := "{\n  let c = '}';\n  let x: &'a str = \"hi\";\n}"
	lex := NewLexer([]byte(src), LexerOptions{
		SingleQuoteStrings: false,
		CustomSkip: func(l *Lexer) bool {
			if l.Peek() == '\'' && l.PeekAt(1) != 0 && l.PeekAt(2) == '\'' {
				l.AdvanceN(3)
				return true
			}
			return false
		},
	})

	saved := lex.Save()
	start, end, ok := lex.SkipBalancedBrace()
	if !ok || start != 1 || end != 4 {
		t.Fatalf("got (%d, %d, %v), want (1, 4, true)", start, end, ok)
	}

	lex.Restore(saved)
	if lex.Pos() != 0 || lex.Line() != 1 {
		t.Fatalf("Restore failed: pos=%d line=%d", lex.Pos(), lex.Line())
	}
}
