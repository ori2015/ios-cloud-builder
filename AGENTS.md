# Project Instructions

- Preserve upstream history and keep `upstream` pointed at `MobAI-App/ios-builder`.
- Central-builder changes must never commit private application source or plaintext private build outputs.
- Keep the original repository backend working while adding central-builder behavior behind clear interfaces.
- Treat public Actions logs, artifacts, caches, inputs, summaries, and annotations as publicly observable.
- Never store credentials, AGE identities, Apple signing material, or persistent private-repository tokens in this repository.
- Run `go test ./...`, `go test -race ./...`, `go vet ./...`, and build the CLI before completion.
- Never name a real private project in this repository — code, tests, comments, commit messages, PR titles or bodies. Use example names (`com.example.app`, `ExampleApp`). Enforced by `scripts/git-hooks/pre-push` (enable with `git config core.hooksPath scripts/git-hooks`; terms come from the local registries and `~/.config/ios-builder/private-terms.txt`) and by the `Privacy` workflow (`PRIVATE_TERMS` secret). Add a new app's name to both when registering it.
- Private source is fetched only by `builder-runner fetch-source`, never `actions/checkout`: checkout prints the fetched commit message, and the runner accepts only the commit whose message is `snapshot.CommitMessage(build_id)`.
- Commit with the GitHub noreply address (`17762625+ori2015@users.noreply.github.com`), never a personal email.
