# Demo spec: hello artifacts

Two tiny, independent work packages used to smoke-test the software factory
end-to-end. Both are purely technical (no user-visible surface), so the
acceptance agent is expected to take the `not_applicable` path or verify the
files directly.

## Artifacts

- [ ] T001 Create hello.txt — a file named `hello.txt` in the repository root whose content is exactly the single line `Hello from the software factory`
- [ ] T002 Create numbers.txt — a file named `numbers.txt` in the repository root listing the integers 1 through 5, one per line, in ascending order