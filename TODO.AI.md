# Airports implementation tasks

- [ ] Extend debug `Server-Timing` database measurement to request-scoped database operations beyond persistent rate limiting. The `db`, `render`, and `total` header is already emitted in debug mode and withheld in production; all request database paths still need to report their measured duration.
