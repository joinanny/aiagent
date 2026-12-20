---
name: check-frontend
description: Check a UI change by running it and looking at it. Read after you change HTML, CSS, a component or a page, before you say the screen works; screenshots show what tests do not.
---

# Check the UI by looking

Original skill for AI Agent World. Types and unit tests do not tell you a page
looks right.

1. **Run it.** Start the dev server or open the built page in the background;
   note the URL and the command. Wait until it answers.
2. **Look at it.** Drive a headless browser (Playwright, Puppeteer or the tool
   the repo already has) and take screenshots of the changed screen: the
   desktop width and a phone width (about 390 px). View the image files; read
   them, do not assume.
3. **Check what you changed**, not only the happy path: empty list, long text,
   error state, loading state, a missing image, dark theme if the app has one.
4. **Console and network.** Collect console errors and failed requests from
   that run; a clean console is part of done.
5. **Interact.** Click the control you changed and look again; check keyboard
   focus (Tab) and that text can be read (contrast, not clipped or overlapping).
6. **Compare.** If there is a before, take the same shot there and say what
   differs.
7. **Report** the URL, the screenshots' paths, and anything you could not
   check (a browser you did not have, a state you could not reach). Keep
   screenshots out of the commit unless the repo wants them.

Stop the server you started when you are done.
