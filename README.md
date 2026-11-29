# auto_edit_code

A small Go tool that automatically applies AI-suggested code changes to your files, so you no longer have to copy and paste snippets by hand.

You chat with an AI assistant as usual, save its answer as `response.md`, and run `claude_edit.go`. The tool reads the response, shows you a diff, and updates your source files after you confirm.

- **No API key** and **no network access** needed. Everything runs locally.
- **Standard library only**, no dependencies.
- **Safe by default**: preview, confirmation, and automatic backups.

## How it works

```
 your code + prompt          response.md             your updated code
┌───────────────────┐      ┌──────────────┐      ┌──────────────────────┐
│ paste into the AI │ ───▶│ AI answers   │ ───▶ │go run claude_edit.go │
│ chat              │      │in edit format│      │diff → confirm → write│
└───────────────────┘      └──────────────┘      └──────────────────────┘
```

## Requirements

- Go 1.13 or newer

## Quick start

1. **Get the format instructions** and paste them into your AI chat together with your code and your request:

   ```
   go run claude_edit.go -format
   ```

2. **Save the AI's answer** as `response.md` (download the file if the AI created one, or copy the text into a new file).

3. **Apply it** to your project:

   ```
   go run claude_edit.go -dir "D:\Path\To\Your\Project" -response response.md
   ```

   The tool prints a diff for each file and asks `Apply changes to <file>? [y/N]`. On `y`, the original is saved as `<file>.bak` and the file is updated.

> Tip: run it from the folder that contains `claude_edit.go` and `response.md`, and point `-dir` at the project you want to edit. Quote paths that contain spaces.

## Flags

| Flag        | Default       | Description                                                               |
| ----------- | ------------- | ------------------------------------------------------------------------- |
| `-response` | `response.md` | Path to the response file saved from the AI                               |
| `-dir`      | `.`           | Project folder that the `### FILE:` paths in the response are relative to |
| `-yes`      | off           | Apply all changes without asking for confirmation                         |
| `-dry-run`  | off           | Show the diffs only; write nothing                                        |
| `-format`   | off           | Print the instructions to paste into the AI chat, then exit               |

Flags must come before any other arguments.

## The `response.md` format

Text outside the edit blocks (explanations, headings, markdown fences) is ignored.

### Edit part of a file

```
### FILE: main.go
<<<<<<< SEARCH
	client := &http.Client{}
=======
	client := &http.Client{Timeout: 5 * time.Second}
>>>>>>> REPLACE
```

- `SEARCH` is the exact existing code to replace; `REPLACE` is the new code.
- A file can have several SEARCH/REPLACE blocks. They are applied top to bottom.
- An **empty** `SEARCH` section appends the new lines to the end of the file.

### Replace or create a whole file

```
### FILE: utils/format.go
<<<<<<< WHOLE_FILE
package format

func Hello() string { return "hello" }
>>>>>>> END
```

- On an existing file, this overwrites it (you still get a diff first).
- On a path that does not exist, the file and any missing folders are created.

### Multiple files

Add one `### FILE:` heading per file. Paths are relative to `-dir` and may use forward slashes, even on Windows.

```
### FILE: main.go
<<<<<<< SEARCH
...
=======
...
>>>>>>> REPLACE

### FILE: checker/worker.go
<<<<<<< SEARCH
...
=======
...
>>>>>>> REPLACE
```

## What happens when you run it

1. Reads `response.md` and finds every file and edit block.
2. Loads each target file and applies the edits **in memory only**.
3. Shows a diff (`-` removed, `+` added, with a few lines of context).
4. Asks for confirmation (skipped with `-yes`; nothing is written with `-dry-run`).
5. Writes `<file>.bak` (a copy of the original), then writes the updated file.

Files are handled one at a time, so you can accept some and skip others. A problem in one file does not stop the others; the tool exits with status 1 if any file failed.

## Safety features

- **Preview and confirm** before any file is touched.
- **Automatic backup** to `<file>.bak`. To undo, copy the `.bak` file back over the original.
- **Exact matching**: a SEARCH block must match exactly one place in the file (trailing whitespace differences are ignored). If it is missing or ambiguous, that file is left unchanged.
- **Project folder only**: absolute paths and `..` paths in a response are rejected.
- **Line endings preserved**: Windows (CRLF) files stay CRLF, and file permissions are kept.

## Troubleshooting

| Message                                | Meaning and fix                                                                                                             |
| -------------------------------------- | --------------------------------------------------------------------------------------------------------------------------- |
| `SEARCH text not found in the file`    | Your file differs from the version the AI saw (or the edit was already applied). Send the AI the latest file and ask again. |
| `SEARCH text matches N places`         | The SEARCH snippet is not unique. Ask the AI to include more surrounding lines.                                             |
| `no edit blocks found in the response` | The response is not in the expected format. Run `-format` and give those instructions to the AI.                            |
| `edit block was never closed`          | A `>>>>>>> REPLACE` or `>>>>>>> END` line is missing in `response.md`.                                                      |
| `read file: ...` / file does not exist | Check `-dir` and the `### FILE:` path. Only `WHOLE_FILE` blocks can create new files.                                       |

## Tips

- Give the AI the **latest version of every file it should edit**, plus each file's path relative to your project folder (for example `checker/worker.go`).
- Keep your project in Git. Review changes with `git diff`, and add `*.bak` to `.gitignore`.
- Always build and test after applying changes (`go build ./...`).
- Use `-dry-run` first when you are unsure.

## Limitations

- The AI can only edit code it has seen, and it cannot read your disk. You provide the files.
- It is a text editor, not a compiler: it does not check that the updated code builds.
- Binary files are not supported.
