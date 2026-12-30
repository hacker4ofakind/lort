# Working on Lort

## Frontend stack

The web app is Next.js, shadcn/ui and Tailwind CSS, set up with `pnpm dlx shadcn@latest init -t next`, plus Motion and Tabler icons, with pnpm.

- `design/` (the canvases, `design/components` and `lort.css`) and the Claude Design artifacts are the design, treated like a Figma file. They show how the app looks and behaves. Their React and CSS are not production code: never copy, port or import them into `web/`, and never plan to.
- Build the UI from shadcn/ui components, added with `pnpm dlx shadcn@latest add …` and never written from memory. Use the shadcn component for anything shadcn has, styled through its variants and Tailwind classes. Build only what shadcn lacks, from shadcn parts and Tailwind.
- Style with Tailwind utility classes. Lort's tokens are Tailwind theme variables in `globals.css`, with shadcn's theme variables mapped onto them. No hand-written component CSS.
- If a task seems to need a different approach, ask before doing it, and say so in the plan.

## Review process for every PR

Reviews are CodeRabbit-Plus, which posts them on the PR. Automatic reviews are off, so each round is started with a label. Waiting for a review, reading it and handling failing CI follow **CodeRabbit-Plus PR reviews** in `pro-skills:working-standards`.

1. **Round 1:** when the PR opens, add the `coderabbit-plus:full` label. Verify each finding against the current code before acting: reproduce it with a failing test where possible, fix what is real, and give a short reason for anything skipped. Take the time to make robust fixes; don't rush. Push one commit.
2. **Round 2:** after that push, add `coderabbit-plus:commit` (`coderabbit-plus:full` if the round 1 fixes span several commits), to catch anything round 1 introduced or missed. Handle it the same way and push.
3. **Docs commit:** after both rounds, make a third commit that brings every doc up to date with what changed: the spec in `.superpowers/specs/`, the plans in `.superpowers/plans/`, `DESIGN.md`, `PRODUCT.md` and any READMEs.

## Merging a PR

A PR is ready to merge only when all of these are done: CI checks pass, both review rounds have been handled, and the docs commit is pushed. CI only needs to pass on the last commit that changed code; a docs-only commit after it (Markdown, specs, plans) doesn't need its own CI run, so merge without waiting for it. Then:

1. Squash-merge it (`gh pr merge <number> --squash --delete-branch`, with the PR number in the commit title, like `… (#6)`).
2. Delete the branch both remotely and locally. `--delete-branch` covers the remote, except when auto-merge does the merge, so check `git ls-remote --heads origin <branch>`; check the local branch is gone too (switch to `main`, pull, then `git branch -d <branch>` if it is still there) and run `git fetch --prune`.
