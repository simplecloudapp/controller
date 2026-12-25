# Testing decisions

Decisions from the testability refactor that closed on 2026-07-31. They explain
why the tests are shaped the way they are. `CLAUDE.md` holds the conventions;
this file holds the reasoning that is specific to tests.

## What we do

- Keep HTTP and NATS adapters thin: parse input, call behavior, map the result.
- Put validation, planning, mapping, and error classification in pure functions.
- Define narrow interfaces in the consuming package, around one behavior or
  route family. About five methods is the point to reconsider the boundary.
- Use handwritten fakes at architectural boundaries.
- Use real PostgreSQL for SQL correctness, network isolation, constraints,
  transactions, and concurrency. Use real NATS and Valkey where behavior depends
  on them.
- Assert side-effect counts or ordering only when they are part of the contract:
  zero writes after invalid input, idempotency, publication after commit.
- A test must assert behavior. Executing code, or asserting only that no error
  occurred, is not enough when a stronger observable contract exists.

## What we deliberately do not do

- No interactor type per HTTP route.
- No interface over the whole of `dbscope.NetworkQueries`.
- No generated mocks for sqlc or pgx call sequences.
- No fakes in place of the `dbscope` integration tests.
- No application-owned copies of every sqlc row and parameter type. Using
  `db.*` structs and `pgtype` values directly is an accepted relaxation.
- No silent no-op dependencies in production constructors.
- No coverage gate (decided 2026-11-07, after the refactor). Coverage floors
  and a no-drop ratchet pushed tests that executed lines without checking
  behaviour, and blocked deleting them.

## Transactions

`withNetworkTransaction` stays the concrete transaction shell. When a
transaction body branches substantially, extract it into a free function that
takes a narrow query interface. Begin, commit, and rollback stay covered by the
real-PostgreSQL integration tests.

## When to add a use-case package

Only when one of these is true:

- HTTP and another driver need the same operation.
- The same invariant is implemented in more than one package.
- An extracted operation needs queries plus more than two other collaborators.
- A consumer interface grows across route-family boundaries.

## Gates

`make check` runs the fast and integration suites separately. Both write a
coverage profile to `.coverage/` and print per-package coverage, for reading,
not as a gate. `make smoke` is the release procedure; see
[release-smoke.md](release-smoke.md).
