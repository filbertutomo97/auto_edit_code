// claude_edit.go
//
// A small CLI that sends one or more source files plus an instruction to the
// Claude API, then writes Claude's updated version back to disk (after showing
// a diff and asking for confirmation).
//
// Setup:
//   export ANTHROPIC_API_KEY="your-key"        (macOS/Linux)
//   setx ANTHROPIC_API_KEY "your-key"          (Windows, then reopen terminal)
//
// Usage (flags must come BEFORE file names):
//   go run claude_edit.go -prompt "add error handling and doc comments" main.go
//   go run claude_edit.go -prompt "rename getData to fetchData" -yes a.go b.go
//   go run claude_edit.go -prompt "refactor into smaller functions" -dry-run main.go
//
// Merge a snippet you got from a chat answer (no manual copy/paste into the code):
//   1. Save the snippet to a text file, e.g. snippet.txt
//        macOS:   pbpaste > snippet.txt
//        Windows: Get-Clipboard > snippet.txt   (PowerShell)
//        Linux:   xclip -o > snippet.txt
//   2. go run claude_edit.go -snippet snippet.txt main.go
//      (add -prompt "put it inside handleLogin" to say where it should go)
//
// Or build once:
//   go build -o claude-edit claude_edit.go
//   ./claude-edit -prompt "..." path/to/file.go
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	apiURL       = "https://api.anthropic.com/v1/messages"
	apiVersion   = "2023-06-01"
	defaultModel = "claude-sonnet-5-5"
)

const systemPrompt = `You are a precise code-editing assistant.
You will receive one source file and an instruction describing a change.

Respond in exactly this format and nothing else:

<explanation>
One to five short sentences describing what you changed and why.
</explanation>
<updated_file>
THE COMPLETE UPDATED FILE CONTENT
</updated_file>

Rules:
- Always return the COMPLETE file, never a snippet, and never use placeholders such as "... rest of code ...".
- Do not wrap the file in markdown code fences.
- Preserve the existing language, formatting, naming style, and unrelated code.
- If no change is needed, return the file unchanged and say so in the explanation.`

// ---------- API types ----------

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type request struct {
	Model     string    `json:"model"`
	MaxTokens int       `json:"max_tokens"`
	System    string    `json:"system"`
	Messages  []message `json:"messages"`
}

type apiError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type response struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StopReason string    `json:"stop_reason"`
	Error      *apiError `json:"error,omitempty"`
}

type config struct {
	apiKey    string
	model     string
	prompt    string
	snippet   string
	maxTokens int
	autoYes   bool
	dryRun    bool
}

// ---------- main ----------

func main() {
	prompt := flag.String("prompt", "", "instruction describing the change (required unless -snippet is used)")
	snippetFile := flag.String("snippet", "", "path to a text file holding a code snippet to merge into the target file(s)")
	model := flag.String("model", envOr("CLAUDE_MODEL", defaultModel), "Claude model ID (or set CLAUDE_MODEL)")
	maxTokens := flag.Int("max-tokens", 8000, "maximum output tokens (raise for large files)")
	yes := flag.Bool("yes", false, "apply changes without asking for confirmation")
	dry := flag.Bool("dry-run", false, "show the diff but do not write any files")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: %s -prompt \"instruction\" [flags] file1 [file2 ...]\n\nFlags (must come before file names):\n", filepath.Base(os.Args[0]))
		flag.PrintDefaults()
	}
	flag.Parse()

	files := flag.Args()
	if (*prompt == "" && *snippetFile == "") || len(files) == 0 {
		flag.Usage()
		os.Exit(2)
	}

	snippet := ""
	if *snippetFile != "" {
		b, err := os.ReadFile(*snippetFile)
		if err != nil {
			fatal(fmt.Errorf("read snippet file: %w", err))
		}
		snippet = strings.TrimSpace(string(b))
		if snippet == "" {
			fatal(errors.New("snippet file is empty"))
		}
	}

	apiKey := os.Getenv("ANTHROPIC_API_KEY")
	if apiKey == "" {
		fatal(errors.New("ANTHROPIC_API_KEY is not set"))
	}

	cfg := config{
		apiKey:    apiKey,
		model:     *model,
		prompt:    *prompt,
		snippet:   snippet,
		maxTokens: *maxTokens,
		autoYes:   *yes,
		dryRun:    *dry,
	}

	failed := 0
	for _, f := range files {
		if err := processFile(f, cfg); err != nil {
			fmt.Fprintf(os.Stderr, "✗ %s: %v\n", f, err)
			failed++
		}
	}
	if failed > 0 {
		os.Exit(1)
	}
}

// ---------- core logic ----------

func processFile(path string, cfg config) error {
	orig, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read file: %w", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}

	instruction := cfg.prompt
	if cfg.snippet != "" {
		if instruction == "" {
			instruction = "Merge the snippet below into the file."
		}
		instruction += "\n\nSnippet to apply (merge it into the correct place in the file, " +
			"replacing any existing code it supersedes, without duplicating code):\n" +
			"<snippet>\n" + cfg.snippet + "\n</snippet>"
	}

	userMsg := fmt.Sprintf(
		"File name: %s\n\nInstruction:\n%s\n\n<current_file>\n%s\n</current_file>",
		filepath.Base(path), instruction, string(orig),
	)

	fmt.Printf("→ Asking %s to update %s ...\n", cfg.model, path)
	text, stop, err := callClaude(cfg, systemPrompt, userMsg)
	if err != nil {
		return err
	}
	if stop == "max_tokens" {
		return errors.New("response was cut off (hit max tokens); raise -max-tokens and retry. Nothing was changed")
	}

	explanation, _ := extractTag(text, "explanation")
	updated, ok := extractTag(text, "updated_file")
	if !ok {
		return errors.New("response did not contain an <updated_file> block; nothing was changed")
	}
	updated = cleanFileContent(updated)

	if strings.TrimSpace(explanation) != "" {
		fmt.Printf("\nClaude: %s\n", strings.TrimSpace(explanation))
	}

	if updated == string(orig) {
		fmt.Println("✓ No changes needed.")
		return nil
	}

	showDiff(path, orig, []byte(updated))

	if cfg.dryRun {
		fmt.Println("(dry-run) no files written.")
		return nil
	}

	if !cfg.autoYes && !confirm(fmt.Sprintf("Apply changes to %s?", path)) {
		fmt.Println("Skipped.")
		return nil
	}

	// Backup the original, then write the update.
	if err := os.WriteFile(path+".bak", orig, info.Mode().Perm()); err != nil {
		return fmt.Errorf("write backup: %w", err)
	}
	if err := os.WriteFile(path, []byte(updated), info.Mode().Perm()); err != nil {
		return fmt.Errorf("write file: %w", err)
	}
	fmt.Printf("✓ Updated %s (backup: %s.bak)\n", path, path)
	return nil
}

func callClaude(cfg config, system, user string) (text, stopReason string, err error) {
	body, err := json.Marshal(request{
		Model:     cfg.model,
		MaxTokens: cfg.maxTokens,
		System:    system,
		Messages:  []message{{Role: "user", Content: user}},
	})
	if err != nil {
		return "", "", err
	}

	req, err := http.NewRequest(http.MethodPost, apiURL, bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("x-api-key", cfg.apiKey)
	req.Header.Set("anthropic-version", apiVersion)

	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", "", err
	}

	var parsed response
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", "", fmt.Errorf("bad API response (HTTP %d): %s", resp.StatusCode, truncate(string(raw), 300))
	}
	if resp.StatusCode != http.StatusOK || parsed.Error != nil {
		msg := truncate(string(raw), 300)
		if parsed.Error != nil {
			msg = parsed.Error.Type + ": " + parsed.Error.Message
		}
		return "", "", fmt.Errorf("API error (HTTP %d): %s", resp.StatusCode, msg)
	}

	var sb strings.Builder
	for _, c := range parsed.Content {
		if c.Type == "text" {
			sb.WriteString(c.Text)
		}
	}
	return sb.String(), parsed.StopReason, nil
}

// ---------- helpers ----------

// extractTag returns the text between <tag> and the LAST </tag>, so file
// contents that mention the tag name internally don't break parsing.
func extractTag(s, tag string) (string, bool) {
	open, closeTag := "<"+tag+">", "</"+tag+">"
	start := strings.Index(s, open)
	end := strings.LastIndex(s, closeTag)
	if start == -1 || end == -1 || end < start {
		return "", false
	}
	return s[start+len(open) : end], true
}

// cleanFileContent strips the wrapper newlines and any accidental markdown
// fences, and guarantees a single trailing newline.
func cleanFileContent(s string) string {
	s = strings.Trim(s, "\r\n")
	if strings.HasPrefix(s, "```") {
		if i := strings.Index(s, "\n"); i != -1 {
			s = s[i+1:]
		}
		s = strings.TrimSuffix(strings.TrimRight(s, "\r\n"), "```")
		s = strings.Trim(s, "\r\n")
	}
	return s + "\n"
}

func showDiff(path string, orig, updated []byte) {
	diffBin, err := exec.LookPath("diff")
	if err != nil {
		fmt.Printf("\n(no `diff` tool found) %d lines -> %d lines\n",
			bytes.Count(orig, []byte("\n")), bytes.Count(updated, []byte("\n")))
		return
	}
	tmp, err := os.CreateTemp("", "claude-edit-*"+filepath.Ext(path))
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	tmp.Write(updated)
	tmp.Close()

	fmt.Println()
	cmd := exec.Command(diffBin, "-u", path, tmp.Name())
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	_ = cmd.Run() // diff exits 1 when files differ; that's expected
	fmt.Println()
}

func confirm(q string) bool {
	fmt.Printf("%s [y/N]: ", q)
	ans, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	ans = strings.ToLower(strings.TrimSpace(ans))
	return ans == "y" || ans == "yes"
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
