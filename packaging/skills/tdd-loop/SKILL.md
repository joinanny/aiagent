---
name: tdd-loop
description: Build a feature or fix a bug test-first (red, green, one slice at a time). Read before writing implementation code for new behavior, and when a change has no test yet.
---

# Test-first loop

Source and license: see NOTICE.

## What a good test is

It checks behavior through the public interface, not internals. Code may change
entirely; the test should not. Name it as a specification: "user can check out
with a valid cart".

## Where tests go

Pick the seam first: the public boundary where you can see the behavior without
reaching inside (a function, an HTTP route, a CLI command). Write down the seams
you will test, with one line on what each catches and misses, and tell the person
before you write tests. Do not test at a seam you have not named.

## The loop

1. **Red.** Write one failing test for one behavior. Run it and see it fail for
   the right reason.
2. **Green.** Write only enough code to pass it. No speculative features.
3. Repeat with the next behavior. One test, one implementation, then the next:
   never write all tests first, then all code. Each test responds to what the
   last cycle taught you.
4. Refactor only when green, and run the tests after each step.

## Anti-patterns

- Mocks of your own internal collaborators, tests of private methods, or checks
  through a side channel (reading the database instead of using the interface).
  The tell: the test breaks on a refactor that changes no behavior.
- Tautological tests: the expected value is computed the way the code computes
  it. Take it from a literal, a worked example or the spec.
- Mock only what you do not own or cannot run (network, clock, payment
  provider); use a real or in-memory version of the rest.

## Before you hand in

Run the new tests and the package's tests; report the real result. A bug fix
starts with a test that fails on the bug.
