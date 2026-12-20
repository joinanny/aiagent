---
name: frontend-design
description: Distinctive visual design for new UI or a reshaped one. Read before you pick palette, type or layout for a page or component, and when a design starts to look like a template.
---

# Frontend design

Source and license: see NOTICE. Complements `check-frontend` (which checks it works).

Design like a studio that must give each client its own look, not a template.
Make choices that fit this brief, and take a risk when it is justified.

## Start from the subject

Name the product, its audience and the page's main job. If the brief does not,
propose one and confirm. A toy for children and a finance dashboard should look
nothing alike. Use real content and the subject's own world (materials, words,
objects) for visual ideas.

## Plan, check, then build

1. **Plan** briefly: 4 to 6 named hex colors; type families and their roles; a
   layout idea in a few sentences or an ASCII sketch, with alignment; the
   principles that make this page its own.
2. **Check the plan against the brief.** If a part is what you would make for any
   similar page, change it and say what and why.
3. **Build.** Watch CSS specificity so section and element rules do not cancel
   each other (padding and margin between sections especially).
4. **Critique** as you go; look at a screenshot if you can. Remove one accessory.

## Choices

- The first screen opens with the most characteristic thing of the subject:
  a headline, image, demo or interaction. Big number plus small label plus
  gradient is the default; use it only if it is truly best.
- Type carries the personality. One family or two clearly different ones, chosen
  on purpose, with a clear scale. Lines under 80 characters; serif body gets a
  little more line height.
- Structure is information. Use borders, numbering, labels and dividers only when
  they say something. Numbers 01/02/03 only for a real sequence.
- Motion: one planned moment beats scattered effects. Motion that answers a
  person's action is fine.
- Spend boldness in one place; keep the rest quiet.

## Defaults to avoid unless the brief asks

Cream background with serif and terracotta accent; near-black with one acid
accent; newspaper rules and zero radius; identical rounded cards with the same
soft shadow and gradient washes; all-caps tracked eyebrow above every heading;
one word of a headline in another color or italic; dot-joined meta strings; an
arrow on every link. The brief's own words always win.

## Quality floor

Responsive to mobile, visible keyboard focus, reduced motion respected, readable
contrast, harmonious colors.

## Words

Words are design. Write for the user in plain terms, active voice, sentence case.
A button says what happens ("Save changes"), and keeps its name through the flow.
Errors say what went wrong and how to fix it, without apology. An empty screen
invites an action. Each text does one job.
