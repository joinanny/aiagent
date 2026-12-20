---
name: create-art-assets
description: Order art (icons, images, sprites) from workers and take it back safely. Read when you order or make pictures for another session, or when you receive art and must check it before using it.
---

# Create art assets

For the agent that orders art and the workers that make it, on any CLI.

## The order

Send only what a worker needs, nothing else from your context:

- the subject or word, one line
- reference images (files the worker can open, not a description of them)
- the style, in a few words, plus one approved sample if you have one
- the size and the format, for example 512x512 transparent PNG
- the file naming rule, and a `taskId` per item

For many items of one kind: make ONE sample first, get it approved, then send
the batch (see `choose-flow`).

## Choose a worker by what it can really do

Ask or look at what its session can do: create images, read reference images,
export files. A session that can only check does the checks (size, alpha,
packing) and makes no art. Do not send art to a worker that cannot make it.

## What a worker returns

- the original files, not only screenshots
- previews (small, for a quick look)
- `manifest.json`: one entry per item, linking `taskId` to `assetId`, with the
  file name, size and `sha256`

## Take-back check (the orderer)

1. Open the originals on your own side. A path that exists only on the worker's
   machine counts as NOT delivered: ask for the files to be copied or sent.
2. Compute the `sha256` of each file and compare with the manifest.
3. Check size, format and alpha against the order.
4. Assemble the assets into the real scene or screen and check the real size
   there. A file that passes alone can still look wrong in place.

## Fixing

Fix only the items that failed. Send back the `assetId` with one line about
what is wrong, and keep the rest. Do not re-order the whole batch.

## While you wait

Do other work. Do not poll a worker. Check its done marker or the manifest when
you are next free.
