## Summary

<!-- Briefly describe what this PR changes and why. -->

## Type of Change

- [ ] Bug fix
- [ ] Feature / enhancement
- [ ] Documentation / ADR
- [ ] Build / CI / packaging
- [ ] Refactor / chore

## Verification Checklist

- [ ] `make check` passes (`fmt-check`, `lint`, `test`, `repo-check`, `product-check`)
- [ ] Desktop tests pass (`CGO_ENABLED=0 go test -tags purego -count=1 ./...` on macOS/Windows, or `-tags purego,gtk3` on Linux)
- [ ] Relevant documentation (`README.md`, `docs/`) and ADRs (`docs/DECISIONS/`) updated if architecture, security, or behavior changed
- [ ] Confirmed zero secrets, real databases (`*.db`), auth files (`.audible/`, `.authcode`), or audio/media files are staged or committed
