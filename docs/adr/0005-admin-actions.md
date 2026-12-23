# 0005: A room's merge request is the admin's two decisions, carried as a git bundle

Status: accepted by the owner (2026-12-22).

## Context

A room's agent commits in its own OS user and cannot push. The admin passed the
work on the web and then told an admin session by hand. Anything the service
reads from a room (review files, repository configuration, names) is written by
the room, and on an `--os-users` host the main service is root.

## Decision

- A request is made only by the admin's pass of a room's review, and needs a
  second approval before anything is sent.
- The commit travels as a git bundle made by the room's own instance. The main
  service never runs git in a room's checkout.
- The admin session is told with a fixed template of validated fields and
  reports back with a command that can only close a sent request.
- When it is not certain that nothing was typed, the service does not send
  again by itself.
- Phase 1 pushes use the existing `review` kind, so the phone app is unchanged.

## Consequences

Rooms must run a release that has the bundle route. Bundles are limited to
20 MB. The reported result is not verified against GitLab. Details:
`docs/SECURITY.md`, "Admin actions".

## Change, 2026-12-23

The owner lets a room's user pass their own room's reviews: work stood still
waiting for the admin. The pass only makes the request; the admin's approval is
now the one check before a merge, so the card marks work the room passed itself
and links to its code changes.
