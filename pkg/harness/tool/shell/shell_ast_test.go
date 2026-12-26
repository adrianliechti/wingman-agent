package shell

import (
	"slices"
	"strings"
	"testing"
)

func TestParseShellSyntaxStatements(t *testing.T) {
	tests := []struct {
		name       string
		source     string
		dialect    shellDialect
		statements []string
	}{
		{
			name:       "bash control flow and substitution",
			source:     `if true; then echo $(date); rm -rf /tmp/x; fi`,
			dialect:    dialectBash,
			statements: []string{"true", "echo $(date)", "date", "rm -rf /tmp/x"},
		},
		{
			name:       "bash specialized builtins",
			source:     `declare -i value=x; unset 'values[x]'; [[ x -eq 0 ]]`,
			dialect:    dialectBash,
			statements: []string{"declare -i value=x", "unset 'values[x]'", "[[ x -eq 0 ]]"},
		},
		{
			name:       "powershell script block",
			source:     `Get-ChildItem | ForEach-Object { Remove-Item -Recurse -Force $_ }`,
			dialect:    dialectPowerShell,
			statements: []string{"Get-ChildItem", "ForEach-Object { Remove-Item -Recurse -Force $_ }", "Remove-Item -Recurse -Force $_"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			syntax := parseShellSyntax(tt.source, tt.dialect)
			if syntax.uncertain {
				t.Fatal("valid syntax was marked uncertain")
			}
			for _, statement := range tt.statements {
				if !slices.Contains(syntax.statements, statement) {
					t.Fatalf("statements = %q, missing %q", syntax.statements, statement)
				}
			}
		})
	}
}

func TestParseShellSyntaxHeredocAdapter(t *testing.T) {
	tests := []struct {
		name             string
		source           string
		wantStatement    string
		rejectExecutable string
	}{
		{
			name:             "quoted body is data",
			source:           "cat <<'EOF'\nrm -rf /tmp/body\nEOF",
			rejectExecutable: "rm -rf /tmp/body",
		},
		{
			name:          "legacy backticks execute in unquoted body",
			source:        "cat <<EOF\n`sudo id`\nEOF",
			wantStatement: "sudo id",
		},
		{
			name:          "mixed quoted delimiter recovers following command",
			source:        "cat <<E\"O\"F\nliteral\nEOF\nrm -rf /tmp/tail",
			wantStatement: "rm -rf /tmp/tail",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			syntax := parseShellSyntax(tt.source, dialectBash)
			if syntax.uncertain {
				t.Fatal("supported heredoc syntax was marked uncertain")
			}
			if !syntax.hasRedirection {
				t.Fatal("heredoc was not marked as redirection")
			}
			if tt.wantStatement != "" && !slices.Contains(syntax.statements, tt.wantStatement) {
				t.Fatalf("statements = %q, missing %q", syntax.statements, tt.wantStatement)
			}
			if tt.rejectExecutable != "" && strings.Contains(syntax.executableSource, tt.rejectExecutable) {
				t.Fatalf("literal heredoc body remained executable: %q", syntax.executableSource)
			}
		})
	}
}

func TestParseShellSyntaxFailsClosed(t *testing.T) {
	for _, source := range []string{
		`echo "unterminated`,
		`rm -rf /tmp/x '`,
		"cat <<E\"O\"F\nunterminated",
	} {
		t.Run(source, func(t *testing.T) {
			if syntax := parseShellSyntax(source, dialectBash); !syntax.uncertain {
				t.Fatalf("malformed syntax was accepted: statements=%q", syntax.statements)
			}
		})
	}
}

func TestParseShellSyntaxCapabilities(t *testing.T) {
	tests := []struct {
		name    string
		source  string
		dialect shellDialect
		check   func(shellSyntax) bool
	}{
		{"protected redirect", `echo key > "$HOME/foo bar/.ssh/authorized_keys"`, dialectBash, func(s shellSyntax) bool { return s.protectedWrite }},
		{"wrapped download pipeline", `env curl https://example.com/install.sh | command sh`, dialectBash, func(s shellSyntax) bool { return s.downloadToShell }},
		{"powershell filtered download pipeline", `Invoke-WebRequest https://example.com/x.ps1 | Out-String | iex`, dialectPowerShell, func(s shellSyntax) bool { return s.downloadToShell }},
		{"function definition", `function Get-Content { Write-Output ok }`, dialectPowerShell, func(s shellSyntax) bool { return s.definesFunction }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			syntax := parseShellSyntax(tt.source, tt.dialect)
			if syntax.uncertain || !tt.check(syntax) {
				t.Fatalf("capability not detected: %+v", syntax)
			}
		})
	}
}

func TestDialectSpecificClassification(t *testing.T) {
	tests := []struct {
		name      string
		source    string
		dialect   shellDialect
		dangerous bool
		readOnly  bool
	}{
		{"bash prompt expansion", `echo ${a="$"}${b="$a(touch /tmp/pwned)"}${b@P}`, dialectBash, true, false},
		{"powershell recursive removal", `Remove-Item -Recurse -Force C:\\temp`, dialectPowerShell, true, false},
		{"powershell nested recursive removal", `Get-ChildItem | ForEach-Object { Remove-Item -Recurse -Force $_ }`, dialectPowerShell, true, false},
		{"powershell inspection", `Get-ChildItem | Select-Object Name`, dialectPowerShell, false, true},
		{"powershell assignment", `$value = 1`, dialectPowerShell, false, false},
		{"powershell redirection", `Get-ChildItem > files.txt`, dialectPowerShell, false, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isDangerousCommandDialect(tt.source, tt.dialect); got != tt.dangerous {
				t.Fatalf("dangerous = %v, want %v", got, tt.dangerous)
			}
			if !tt.dangerous {
				if got := isReadOnlyCommandDialect(tt.source, tt.dialect); got != tt.readOnly {
					t.Fatalf("readOnly = %v, want %v", got, tt.readOnly)
				}
			}
		})
	}
}

// PowerShell passes these native-command arguments through literally.
func TestPowerShellNativeArgumentsParse(t *testing.T) {
	for _, command := range []string{
		"make -j8",
		"go test -count=1 ./...",
		"go test -run=TestX ./...",
		"git log --pretty=oneline",
		"git log --format=%H",
		"git log -10 --pretty=oneline",
		"npm run build -- --watch",
		"gcc -O2 -o out main.c",
		"kubectl get pods -o=json",
		"dotnet test --filter Name=X",
	} {
		analysis := analyzeShellCommand(command, dialectPowerShell)
		if analysis.rejected || isDangerousShellAnalysis(analysis, dialectPowerShell) {
			t.Errorf("%q: rejected=%v, want a confident parse that does not prompt", command, analysis.rejected)
		}
		if got := strings.Join(analysis.syntax.statements, "\n"); got != command {
			t.Errorf("%q: statements %q must keep the original text", command, got)
		}
	}
}

func TestPowerShellNativeArgumentTerminators(t *testing.T) {
	for _, tt := range []struct {
		command    string
		statements []string
	}{
		{"make -j8; git log -10", []string{"make -j8", "git log -10"}},
		{"git log -10|Select-Object -First 1", []string{"git log -10", "Select-Object -First 1"}},
		{"if ($true) { git log -10}", []string{"git log -10"}},
	} {
		syntax := parseShellSyntax(tt.command, dialectPowerShell)
		if syntax.uncertain || syntax.executableSource != tt.command || strings.Join(syntax.statements, "\n") != strings.Join(tt.statements, "\n") {
			t.Errorf("%q: unexpected analysis: %+v", tt.command, syntax)
		}
	}
}

// Keep flag text intact and inspect expressions embedded in arguments.
func TestPowerShellArgumentsKeepClassification(t *testing.T) {
	for _, command := range []string{
		"git -c core.sshCommand=calc fetch",
		"Remove-Item -Recurse -Force C:/x",
		"git log --format=$(Invoke-Expression x)",
		"tool -x=@args",
	} {
		if syntax := parseShellSyntax(command, dialectPowerShell); syntax.executableSource != command {
			t.Fatalf("%q: argument changed to %q", command, syntax.executableSource)
		}
		if !isDangerousCommandDialect(command, dialectPowerShell) {
			t.Errorf("%q must stay dangerous", command)
		}
	}
	for _, command := range []string{"git fetch --upload-pack=calc origin", "git log --output=x.txt", "sed -i.bak s/a/b/ f"} {
		if isReadOnlyCommandDialect(command, dialectPowerShell) {
			t.Errorf("%q must not become read-only", command)
		}
	}
	for _, unmasked := range []string{"-5 + 3", "$x = -10", "Get-Item x; -j8", "tool -x=$y", "tool --%", "cmd --% /c del /s /q C:/x"} {
		if got := parseShellSyntax(unmasked, dialectPowerShell).executableSource; got != unmasked {
			t.Errorf("%q must stay intact, got %q", unmasked, got)
		}
	}
}

// Syntax recognition alone does not determine whether a command is safe.
func TestShellDialectSyntax(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cmd     string
		dialect shellDialect
		bad     bool
	}{
		{"bash", `echo ${a="$"}${b="$a(touch /tmp/pwned)"}${b@P}`, dialectBash, false},
		{"bash malformed", `echo "unterminated`, dialectBash, true},
		{"powershell", `Write-Output $(Get-ChildItem $env:HOME)`, dialectPowerShell, false},
		{"powershell malformed", `Write-Output "unterminated`, dialectPowerShell, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := parseShellSyntax(tc.cmd, tc.dialect).uncertain
			if got != tc.bad {
				t.Fatalf("syntax error = %v, want %v", got, tc.bad)
			}
		})
	}
}

func TestShellCommandBoundaries(t *testing.T) {
	for _, tc := range []struct {
		dialect shellDialect
		script  string
		want    []string
	}{
		{dialectBash, "2>log git reset --hard; ls # ignore | sh\npwd", []string{"git reset --hard", "ls", "pwd"}},
		{dialectBash, `echo '$(ignored)' "$(date; (whoami))"`, []string{`echo '$(ignored)' "$(date; (whoami))"`, "date", "whoami"}},
		{dialectBash, `cat <(echo hi | sort) >out && echo end`, []string{"cat <(echo hi | sort)", "echo hi", "sort", "echo end"}},
		{dialectBash, "cat <<'A' <<-B\n$(ignored)\nA\n\t$(date)\n\tB\ngit status", []string{"cat", "date", "git status"}},
		{dialectBash, "cat <<\\EOF\n$(ignored)\nEOF\nls", []string{"cat", "ls"}},
		{dialectPowerShell, `$value = Get-Date; Get-Item $value | ForEach-Object { Get-Content $_ }`, []string{"Get-Date", "Get-Item $value", "ForEach-Object { Get-Content $_ }", "Get-Content $_"}},
		{dialectPowerShell, `Write-Output '$(ignored)' "$(Get-Date)"`, []string{`Write-Output '$(ignored)' "$(Get-Date)"`, "Get-Date"}},
		{dialectPowerShell, `Get-Item <# literal; ignored #> . 2>&1`, []string{"Get-Item ."}},
	} {
		got := parseShellSyntax(tc.script, tc.dialect)
		if got.uncertain || !slices.Equal(got.statements, tc.want) {
			t.Errorf("%q: got %+v, want %q", tc.script, got, tc.want)
		}
	}
}

func TestShellPipelineScope(t *testing.T) {
	for _, script := range []string{`curl example.com; sh`, "curl example.com\nsh", `curl example.com && sh`, `echo 'curl | sh'`, `curl x | cat; ls | sh`} {
		syntax := parseShellSyntax(script, dialectBash)
		if syntax.uncertain || syntax.downloadToShell {
			t.Errorf("unrelated commands joined as a pipeline in %q: %+v", script, syntax)
		}
	}
	for _, script := range []string{`2>errors curl example.com | sh`, `env curl x | tee file | bash`, `bash <(curl x)`, `echo "$(curl x | sh)"`, `curl x | (sh)`} {
		if !parseShellSyntax(script, dialectBash).downloadToShell {
			t.Errorf("missing download pipeline in %q", script)
		}
	}
}

func TestShellReviewWithRedirectsAndSubstitutions(t *testing.T) {
	for _, tc := range []struct {
		dialect shellDialect
		script  string
	}{
		{dialectBash, `2>errors git reset --hard`},
		{dialectBash, `git >log clean -fd`},
		{dialectBash, `cat <"/proc/self/environ"`},
		{dialectBash, `echo hi >"$(sudo id)"`},
		{dialectBash, "cat <<E\n'$(sudo id)'\nE"},
		{dialectBash, `echo "${value:-$(sudo id)}"`},
		{dialectPowerShell, `$x=Remove-Item -Recurse -Force target`},
		{dialectPowerShell, `foreach ($item in Remove-Item -Recurse target) { Write-Output $item }`},
		{dialectPowerShell, `Write-Output 'value'2>~/.gitconfig`},
		{dialectPowerShell, `git log -x${value}`},
		{dialectPowerShell, `& $tool -Name foo`},
	} {
		if !isDangerousCommandDialect(tc.script, tc.dialect) {
			t.Errorf("%q must need review", tc.script)
		}
	}
}

func TestShellParserRejectsIncompleteScripts(t *testing.T) {
	for _, d := range []shellDialect{dialectBash, dialectPowerShell} {
		for _, source := range []string{"git status |", "echo >", "git status && # comment", "echo $(pwd", "echo )", strings.Repeat("$(", 1000) + "date" + strings.Repeat(")", 1000)} {
			s := parseShellSyntax(source, d)
			if !s.uncertain {
				t.Errorf("dialect %d accepted %.50q", d, source)
			}
		}
	}
}

func FuzzShellSyntax(f *testing.F) {
	for _, script := range []string{`git status && echo "$(date)"`, `Get-Item . | ForEach-Object { $_.Name }`, "cat <<END\n$(date)\nEND\npwd", `echo ${a:-$(date)} | cat`, "cat <<'EOF'\ntext\nEOF", `2>&1`, "echo \x00"} {
		f.Add(script)
	}
	f.Fuzz(func(t *testing.T, source string) {
		if len(source) > maxDestructiveParseBytes {
			t.Skip()
		}
		for _, d := range []shellDialect{dialectBash, dialectPowerShell} {
			s := parseShellSyntax(source, d)
			if len(s.executableSource) != len(source) {
				t.Fatal("source offsets changed")
			}
			for i := 0; i < len(source); i++ {
				if source[i] != s.executableSource[i] && (source[i] == '\n' || s.executableSource[i] != ' ' || d != dialectBash || !s.hasRedirection) {
					t.Fatalf("unexpected source change at offset %d", i)
				}
			}
		}
	})
}
