# Contributing

Bug reports, questions and small pull requests are welcome. This is a personal
project, so there is no promised response time.

- **Bug:** open an issue with the bug report template.
- **Small fix:** open a pull request.
- **Larger change:** open an issue first, so that we agree on it before you
  spend time on the code.
- **Security problem:** report it
  [privately](https://github.com/rdias66/radius-loadgen/security/advisories/new),
  not in an issue.

Never post shared secrets, passwords or real subscriber data.

## Before you open a pull request

You need Go 1.25.5 or later and
[golangci-lint](https://golangci-lint.run) 2.12.

```bash
gofmt -l .
go vet ./...
go test ./...
golangci-lint run ./...
```

`gofmt` must print nothing. If you changed the Docker stack or the API, start
the stack and run its smoke test too:

```bash
docker compose --profile loadgen up -d --build
sh infra/scripts/tests/api-smoke.sh
```

CI runs the same checks, with the race detector on. Add a test for a change in
behavior, and update `REFERENCE.md` if you change a flag, an endpoint or a
variable.

By contributing you agree that your work is published under the license of the
files you change; see [License](README.md#license).
