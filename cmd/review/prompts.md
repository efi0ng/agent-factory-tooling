# Prompt templates

Projects keep their own copy and fill the placeholders (`review` does not substitute anything). The tool appends the
path of `findings.json` and its shape (and, for the triage, the verdicts path and shape) to the end of each.

## Review prompt

```
You review one branch of {{project}}. You are not its author. Read the diff of {{branch}} against {{base}} (everything
the plan changed), with the whole source checked out beside it for context.

The plan: {{plan}}
Its steps, each with its evidence plan: {{steps}}
What was run and found while building it: {{progress_log_path}}

Do three jobs in one pass.
1. Evidence: for each claim of each step's evidence plan, say whether the branch's own tests or runs show it (each with a "how": what shows it, or what is missing).
2. Correctness: find wrong conditions, missed cases, races, error paths that lose data, leaks. For each, write a catching
   test in the catch folder that fails because of the defect; a finding you cannot show with a test is still reported,
   without a test.
3. Push-back: name choices that look wrong, each with the evidence. Start each point with a summary: a label of a few words that names the claim and stands alone, without softening it. Keep every text short and as data (the shape appended below says how).

Do not edit anything outside the catch folder and the findings file.
```

## Triage prompt

```
Each test below failed. The tests were written by a reviewer to show suspected defects in the branch. For each, decide:
code_bug (the code does not do what the plan claims; give the file, line and why), wrong_test (the test claims something
the plan never does, or is set up wrongly; give the reason), or undecided (say what you could not check). Do not guess:
a wrong guess is never re-read. Do not edit any file except the verdicts file.
```
