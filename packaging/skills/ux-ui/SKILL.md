---
name: ux-ui
description: UX/UI rules for one product on iOS, Android and web. Read when you build or review a screen, a flow or a string, before you call a screen done, and when the same screen must feel right on each platform.
---

# UX/UI across iOS, Android and web

One product, three surfaces. Keep the meaning the same and let the feel follow
the platform. Apply these as checklists while you build and again when you review.

## 1. What differs, what stays

Follows the platform: back (edge swipe on iOS, system back on Android, browser
back and URLs on web); sheets and dialogs (native style and position); haptics
and gestures; system font; permission prompts; share and save (use the system
sheet or picker); keyboard (type, return key, what it covers); safe areas and
notches; dark mode; text scaling.

Stays identical: the information, the labels, the order of steps, the data, the
names of things, and what each button does. A user who switches device must not
relearn the product.

- [ ] Ask for a permission at the moment it is needed, with one line why.
- [ ] Nothing important sits under a notch, home bar or keyboard.

## 2. Touch and layout

- [ ] Targets at least 44pt (iOS) / 48dp (Android); on web 44px with space between.
- [ ] Frequent actions sit in thumb reach (lower half); destructive ones away from it.
- [ ] One primary action per screen, visibly the strongest; the rest are quieter.

## 3. Text

- [ ] Short, plain words; a button says what it does ("Save photo", not "OK").
- [ ] Room to grow: Thai, Japanese and Russian can run 30-100% longer or taller than English. Wrap, do not clip.
- [ ] The key information (name, price, time, error) is never truncated; truncate only the extra.
- [ ] Whole translated sentences; numbers, dates, currency and plurals come from the locale.

## 4. States: design them first

Draw these before the happy path.

- [ ] Loading: a placeholder shaped like the content, not a lone spinner.
- [ ] Empty: say what belongs here and offer the action that fills it.
- [ ] Error: say what failed in plain words and give the next step (retry, edit, contact).
- [ ] Offline: show what is already there, say what is stale, queue or refuse clearly.
- [ ] Long lists page in and keep position; very long text or one long word still fits.

## 5. Feedback

- [ ] Every action shows its result: saved, sent, failed.
- [ ] Show it where the eye is, never over the input being typed in.
- [ ] Prefer undo to "Are you sure?". Keep a confirm dialog for what cannot be undone, and name the thing in it.

## 6. Accessibility

- [ ] Text contrast at least 4.5:1 (3:1 for large text and icons); never colour alone to carry meaning.
- [ ] Icon-only controls and images have screen-reader labels; focus order follows the visual order.
- [ ] Respect reduced motion: swap movement for a fade or nothing.
- [ ] Works at the largest system text size without overlap or lost buttons.

## 7. Responsive web

- [ ] Plan phone, tablet, desktop; set breakpoints where the content breaks, not at device names.
- [ ] No horizontal scroll at any width; media and tables fit or scroll inside their own box.
- [ ] Everything works with keyboard alone (Tab, Enter, Esc) and with a mouse (hover is an extra, never the only way).

## 8. Check it

- [ ] Run at the smallest and the largest supported screen, with large text on.
- [ ] Take a screenshot of each state in section 4 (see `check-frontend`).
- [ ] For every screen ask "what does the user do next?" If the answer is not obvious on screen, fix the screen.

## Before you hand off

1. Same information, labels and flow on iOS, Android and web.
2. Back, sheets, keyboard and permissions feel native on each.
3. One primary action per screen; targets 44pt/48dp or more.
4. Loading, empty, error and offline states exist and were seen.
5. Strings translated, with room to grow; key info not cut.
6. Numbers and dates follow the locale.
7. Every action confirms itself; undo where possible.
8. Contrast, labels, focus order and reduced motion checked.
9. Smallest and largest size, large text, light and dark, no horizontal scroll.
10. Each screen answers "what next?"
