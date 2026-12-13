# Four harnesses

Install and authenticate the tools in the four sibling examples. Set REPO to your trusted checkout and run `ofr plan --trusted --repo "$REPO"` here.
Then run `ofr run --trusted --repo "$REPO" "Suggest a documentation fix"`.

Codex is the configured foreman. Unconditional routing is resolved directly by OFR. The three leaf workers run Claude Code, OpenCode and Antigravity CLI in order. Each gets the current candidate files and transcript. Tool approvals and actual write access depend on each client. Check `ofr runs ID --artifacts` for output.
