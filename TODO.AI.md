# TODO.AI.md

## Remaining AI.md work

- [ ] Finish the byte-preserving YAML rewrite audit for every AI.md PART 5 legacy migration row. Source-edit tests cover scalar, mapping, flow-mapping, block-scalar, CRLF, sequence conversion, exact backups, and unsupported rewrites; verify every migration path preserves unrelated bytes and add regression tests for any gap.
- [ ] Enforce scheduler task deadlines across synchronous Lego DNS provider callbacks. The current wrapper bounds propagation and ACME HTTP operations and checks cancellation before `Present`, but `Present` and `CleanUp` cannot be interrupted while the provider call is running. Add process isolation or a cancelable provider API while keeping task locks held until the operation has stopped.
