# gpunode: share one GPU box with a team over MCP

`gpunode` is a small MCP server, separate from `aiagent serve`, for a GPU
machine that a few teammates use for their own training and test deploys.
They reach it only through MCP (Streamable HTTP, JSON responses) with a
personal token; there is no REST API for them.

Status: **P3** (tokens and roles; admin-set quotas; datasets, training from
fixed recipes, a model registry and test deploys). Signed licences (ed25519)
and the LLM token cap are not built yet; the admin sets quotas directly.

## Roles

| Token | Prefix | Can |
|---|---|---|
| admin (the owner) | `gpa_` | everything, including `user_create`, `user_list`, `user_revoke`, `dataset_register` |
| user | `gpu_` | `node_status`, `my_usage`, and datasets, training, models and deploys in their own workspace |

The admin also has `quota_set` and `user_pause`, and sees, cancels and stops
every user's jobs and deploys. The admin also has a workspace of its own
(`work/admin/`) with the same tools as a user, held only by the card's VRAM
budget, not by a quota. Only the admin may register server datasets (below).

A user never sees admin tools in `tools/list`, and calling one by name is a
JSON-RPC error. Tokens are shown once; only their SHA-256 is stored, in
`~/.local/state/gpunode/tokens.json` (0600). The running server and the CLI
share that file, and each call reads it again, so a user added or revoked from
the CLI takes effect at once.

## Install on the GPU box (WSL Ubuntu)

```sh
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o gpunode ./cmd/gpunode
install -D -m 755 gpunode ~/.local/bin/gpunode
umask 077; gpunode init > ~/gpunode-admin-token.txt   # read it, store it, delete the file
```

Lost the admin token? `gpunode admin rotate` prints a new one once and the
old one stops working at once, also on a running `serve` (it rereads
`tokens.json` on every request). Users and quotas stay. Like `init`, redirect
it to a 0600 file or read it off the terminal.

`gpunode serve` listens on loopback only (default `127.0.0.1:8790`) and
refuses any other address. Run it as a systemd user unit with
`ExecStart=%h/.local/bin/gpunode serve`. Expose it with a cloudflared tunnel
whose ingress sends `gpu.joinanny.com` to `http://127.0.0.1:8790`.

Build the recipe image once on the box (it needs the network once; jobs then
run with `--network=none`):

```sh
podman build -t localhost/gpunode/rfdetr-seg:3 packaging/gpunode/rfdetr-seg
```

The tag is the recipe version. Keep the old tags on the box: a model is served
by the image that trained it, so models from recipe version 1 need
`localhost/gpunode/rfdetr-seg:1` (built from this directory as of `cf17292`)
and those from version 2 need `:2` (as of `e1286ba`). Never rebuild a tag that
is in use; a change to `train.py` or `serve.py` is a new version.

`serve` flags worth knowing: `--reserve-mib 3072` (VRAM kept for Kokoro, the
flare node and Windows; the rest is the scheduler's budget), `--disk-path
/mnt/c --disk-min-gb 50` (uploads are refused when C: runs low, since the WSL
disk lives there), `--container-mem-mib 12288 --container-cpus 8`,
`--dataset-root DIR` (repeatable; see server datasets).

## Server datasets (admin only)

A dataset already on the box (tens of GB, too big for `dataset_upload`) can be
used without copying. Start `serve` with one `--dataset-root` per directory
the admin may register from, e.g. `--dataset-root /home/aiagent/data/node/files`.
Each root is resolved through its symlinks at start; a missing root stops
`serve`. Then, with the admin token:

```json
{"name":"dataset_register","arguments":{"name":"flare-coco-big","path":"/home/aiagent/data/node/files/flare/coco"}}
```

- The path must be absolute and, after every symlink is resolved, a directory
  inside a root (the root itself is allowed). `..` and symlinks that lead out
  are refused, as are paths with `:` or `,` (podman cannot mount them).
- It must have the layout the `rfdetr-seg` recipe reads: `train/` and `valid/`,
  each with `_annotations.coco.json` with categories (`test/` optional). The
  annotations are read through `os.Root`. Only the annotation files are
  checked, not every image. A YOLO layout (`data.yaml`, `images/`, `labels/`)
  is refused; convert it first (below).
- It becomes a dataset of the admin's workspace: `dataset_list` shows its
  `path`, and `train_submit` with the admin token uses it. The job mounts the
  directory read-only at `/data`; nothing is copied. The path is resolved
  again at submit and when the job starts; if it no longer resolves to the
  same place inside a root, the job is refused or fails.
- `dataset_delete` only unregisters it; gpunode never deletes files there.
- Users never see `dataset_register` in `tools/list`, get a JSON-RPC error if
  they call it, and cannot see or train on the admin's datasets. There is no
  way to hand a server dataset to a user: models trained on it are the
  admin's.

### Convert a YOLO-seg dataset

Run on the box by the admin (it is not an MCP tool):

```sh
gpunode dataset convert-yolo --src ~/data/datasets/seg-r1/flare-color \
  --dst ~/data/coco/seg-r1-flare-color [--box-lines skip-image|rect|skip|no-mask] \
  [--not-annotated flare_stack=stack_ignore.txt]...
```

- Reads `data.yaml` (`train:`, `val:`, optional `test:`, `names:` as a
  `N: name` map, a `- name` list or `[a, b]`, optional `nc:`; `path:` is
  ignored and the split directories are taken relative to `--src`). Labels
  come from the matching `labels/` directory.
- Writes `train/`, `valid/` (from `val`) and `test/`, each with the images and
  `_annotations.coco.json`: polygons in pixels (image size read from the
  jpg/png header), bbox, area, `iscrowd` 0, category ids 0..N-1 in `names`
  order. An image without a label file is kept as a background image.
- Box-only lines (`cls cx cy w h`) have no shape. `skip-image` (default)
  leaves out every image that has one, so no rectangle is taught as a mask and
  no labelled object is taught as background; `rect` keeps them as rectangle
  polygons; `skip` drops the line only; `no-mask` keeps the box and class as a
  `no_mask` annotation (below), which needs recipe version 2.
- `--not-annotated CLASS=LIST` (repeatable) reads a file in `--src` with one
  image file name per line: the images where nobody labelled CLASS. They get
  the class in `not_exhaustive_category_ids` (below). Names without an image
  are counted and listed; a list that matches no image is an error.
- Bad lines (class out of range, not numbers, odd count, outside 0..1, no
  area), unreadable or symlinked images and label files without an image are
  skipped and listed; the counts are printed and saved in
  `convert_report.json`.
- Images are hard-linked when `--dst` is on the same filesystem (no extra
  disk), else copied. `--src` is never written. `--dst` must not exist or be
  empty and must not be inside `--src`. The output is built beside `--dst`,
  checked like `dataset_register` checks it, and only then renamed into place.

### Partial labels

Two optional fields in `_annotations.coco.json` say what was not labelled, so
that training does not teach it as background. A dataset without them is
handled exactly as before.

| Field | On | Meaning |
|---|---|---|
| `"no_mask": true` | annotation | Box and class are known, the shape is not. Needs a `bbox` with a size; `segmentation` must be empty; not on `iscrowd`. |
| `"not_exhaustive_category_ids": [2]` | image (the LVIS name) | Objects of these categories may be in the image without a label. Ids must be in `categories` (at most 63), and the image needs `width` and `height`. |

Uploads and `dataset_register` check both; `dataset_list` shows
`noMaskAnnotations` and `notExhaustiveImages`. Recipe version 1 does not know
the fields, so `train_submit` refuses such a dataset for it. Since version 2
`partial_labels.py` in the image subclasses rfdetr's criterion and matcher:

- `no_mask`: box and class losses as usual, no mask loss, and no mask cost in
  the matching.
- `not_exhaustive_category_ids`: predictions of such a class that match no
  label add nothing to the classification loss. Labelled objects of the class
  still train, and so do the other classes of the same query.
- Validation mAP: both become ignore regions (COCO `iscrowd`), so detections
  on them count neither as right nor as wrong. For `no_mask` objects this holds
  for the box mAP too, because rfdetr has one flag for box and mask: a
  `no_mask` object trains the box and the class, but the validation numbers
  (all classes and per class) say nothing about it. rfdetr's
  F1, precision and recall log lines ignore a region only at IoU 0.5 or more
  and still count such detections as wrong; gpunode does not use them.

Tests of the losses and of the checkpoint choice (CPU, in the image):

```sh
podman run --rm --network=none -v "$PWD/packaging/gpunode/rfdetr-seg:/src:ro" -w /src \
  --entrypoint python localhost/gpunode/rfdetr-seg:3 -m unittest -v test_partial_labels test_class_ap
```

### Which epoch becomes the model

After every epoch rfdetr validates the EMA weights. The epoch with the best
validation **mask** mAP (IoU 0.50:0.95) becomes `model.pth`, and training stops
early when that number has not risen by 0.001 for `patience` epochs. By default it is
the mean over all classes of the dataset.

`"params":{"select_classes":["flame","smoke"]}` (recipe version 3) uses the
mean mask AP of the named classes instead, for the choice and for early
stopping. Use it when one easy class would otherwise decide: `flare_stack`
keeps improving long after `flame` and `smoke` have peaked. All classes train
as before; only the choice of the epoch changes.

- `train_submit` refuses a name that is not a class of the dataset (case
  matters), a name given twice, and the parameter with recipe version 1 or 2.
- The job fails at once when a named class has no mask in `valid/` (only
  `no_mask` or crowd annotations, or none): it would have no AP to pick by.

`model_list` (and `train_status` for the job) shows `classAP`:
`{"flame":{"box":0.31,"mask":0.24},…}`, with `bestEpoch` (from 0) and
`selectClasses` on the model. A value is absent when `valid/` has nothing to
measure it on. Since version 3 `metrics` and `classAP` are those of the saved
epoch; versions 1 and 2 report the last epoch, which may be another one. The
`…_gated` metrics are the means over the selected classes.

## Add a teammate

```sh
gpunode user add lew        # prints the gpu_ token once; hand it over privately
gpunode user list
gpunode user revoke u-…     # ends the token at once
```

The admin can do the same over MCP with `user_create` and `user_revoke`.

A new user has a zero quota and cannot train until the admin sets one:

```sh
gpunode quota set --gpu-min 600 --vram-mib 6000 --images 5000 lew   # flags before the name
```

or over MCP `quota_set {"user":"lew","gpu_minutes":600}` (omitted fields stay).
`user_pause {"user":"lew","paused":true}` stops all of the user's jobs and
deploys at once and refuses new ones; `paused:false` resumes. Lowering a quota
does not stop running work.

## Quotas and the VRAM queue

| Quota | Counts |
|---|---|
| `gpuMinutes` | wall time of training jobs and deploys. `max_minutes` (or `ttl_minutes`) is held from the quota at submit, and only the time actually run is charged when the task ends. |
| `vramMiB` | the most VRAM a user's running tasks may hold together |
| `images` | predictions answered by the user's deploys |

Every task declares `vram_mib`. The scheduler starts a queued task when the
sum reserved by running tasks plus its own fits in the budget (card total minus
`--reserve-mib`) and in the user's `vramMiB`; oldest first, but a small task
may pass a large one that does not fit yet. Under WSL the card cannot be capped
per process (HAMi-core does not work there), so the cap is three layers:
admission by reservation; `GPUNODE_VRAM_FRACTION` in the container, which the
recipe image's `sitecustomize.py` passes to
`torch.cuda.set_per_process_memory_fraction`; and a watchdog that, every 15 s,
stops the most recently started task when the card has less than 256 MiB free.

## Train and deploy (user)

1. `recipe_list`: the fixed recipes and their versions. Today: `rfdetr-seg`,
   RF-DETR-Seg (Apache-2.0) instance segmentation, sizes `nano`/`small`,
   versions 1, 2 (adds partial labels) and 3 (adds `select_classes` and AP per
   class). `train_submit` takes the latest unless `recipe_version` says
   otherwise; a deploy uses the version that trained the model, and
   `base_model` may come from any of them.
2. `dataset_upload`: a zip in COCO layout (`train/` and `valid/`, each with
   `_annotations.coco.json` with polygon `segmentation`; `test/` optional; one
   top folder around them is fine). Send base64 chunks of at most 700 KB:
   `{"name":"stacks-v3","offset":0,"data_base64":"…"}`, then the next offsets,
   with `"done":true` on the last. A failed call says how many bytes the server
   has; resume from there. The zip is unpacked and checked; classes come from
   the train annotations (e.g. `flare_stack`, `flame`, `smoke`, `steam`,
   `cloud`).
3. `train_submit {"recipe":"rfdetr-seg","dataset":"stacks-v3","model":"flare-seg","vram_mib":4096,"max_minutes":120,"params":{"epochs":40,"batch":4}}`.
   Add `"base_model":"flare-seg","base_version":0` to fine-tune from your
   latest version. Follow with `train_status {"id":"j-…"}` and `train_logs`;
   `train_cancel` stops it.
4. On success the job becomes the next version of the model: `model_list`
   shows classes, validation mAP (box and mask) and AP per class.
5. `deploy_create {"model":"flare-seg","version":0,"vram_mib":2048,"ttl_minutes":60}`
   starts a test endpoint that stops by itself after the TTL. When
   `deploy_list` shows `"ready": true`:

   ```sh
   curl -H "Authorization: Bearer gpu_…" --data-binary @frame.jpg \
     "https://gpu.joinanny.com/d/d-…/predict?threshold=0.4"
   ```

   The answer lists detections with class, score, box and mask polygons. Each
   answered image counts against `images`. Only the deploy's owner (and the
   admin) may call it; anyone else gets 404. `deploy_stop` ends it early.

## Netra

Netra is one user, `netra`, like any teammate: the admin runs
`gpunode user add netra` and `gpunode quota set … netra`, and Netra keeps the
`gpu_` token as a secret. Netra speaks MCP over HTTPS: `POST
https://gpu.joinanny.com/mcp` with `Authorization: Bearer gpu_…` and JSON-RPC
`tools/call`, for example

```json
{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"train_submit",
 "arguments":{"recipe":"rfdetr-seg","dataset":"edge-2027-01","model":"flare-seg",
  "base_model":"flare-seg","vram_mib":4096,"max_minutes":180,"params":{"epochs":30}}}}
```

The retraining loop is: export reviewed edge detections as a COCO zip →
`dataset_upload` → `train_submit` with `base_model` → poll `train_status` →
compare `model_list` metrics and `classAP` with the version in service → `deploy_create` to
test → call `/d/<id>/predict`. Netra's quota and VRAM come from its own quota
like anyone's. There is no Netra code in gpunode.

## Workspace layout

`~/.local/state/gpunode/`: `tokens.json` (users, quotas), `state.json` (jobs,
deploys, models, datasets, usage; written only by `serve`), `work/<user id>/`
(`work/admin/` for the admin) with `datasets/<name>/`, `uploads/`, `jobs/<id>/{log.txt,out/}` (`out/model.pth`,
`result.json`, `metrics.csv`) and `deploys/<id>/log.txt`, and `sock/<deploy
id>/serve.sock`. When `serve` restarts, tasks that were running are marked
`lost` (charged up to the last state write) and their containers removed;
stopping `serve` stops running tasks (`interrupted`).

## Connect (teammate)

```sh
claude mcp add --transport http gpu https://gpu.joinanny.com/mcp \
  --header "Authorization: Bearer gpu_…"
```

## Security notes

- Every request needs a valid token. After 10 wrong tokens from one address
  in 5 minutes, that address gets 429. A valid token is checked first and is
  never locked out: behind the tunnel the address comes from
  `Cf-Connecting-Ip`, which anything on the box could forge. When the failure
  table is full (4096 addresses), the address with the fewest failures is
  dropped, so a flood cannot clear a guesser's record.
- A request carrying an `Origin` header gets 403. MCP clients are not
  browsers, so this blocks DNS rebinding.
- The request body is capped at 1 MB. The server has read, write and idle
  timeouts.
- `nvidia-smi` and `podman` run with fixed arguments and no shell. A user
  picks a recipe and typed, range-checked parameters; each becomes one argv
  element. `select_classes` must be class names of the dataset and are passed
  as `--select-class=<name>`, so a name that starts with `-` is still a value.
  Tool arguments with unknown fields are refused.
- Containers: rootless podman, `--network=none`, `--cap-drop=all`,
  `--security-opt=no-new-privileges`, `--pids-limit=2048`, memory (no swap)
  and CPU limits, GPU through CDI. Mounts: the user's dataset (read-only), the
  job's `out/` (read-write), a base checkpoint or model directory (read-only)
  and the deploy's socket directory. A registered server dataset is mounted
  read-only from its path under a `--dataset-root`. Nothing else from the host, no other
  user's files, no gpunode state. The root filesystem is not read-only because
  the nvidia CDI hook must write the ld cache; the container is removed when
  it ends. Users never upload weights, so no user-supplied pickle is loaded.
- Dataset zips are unpacked through `os.Root` into a fresh directory; entries
  with `..`, absolute paths, backslashes, symlinks or other non-regular files
  are refused, and the file count (200k) and unpacked bytes (8 GB) are capped,
  counting what is really inflated. One zip may be up to 4 GB and a user's
  datasets up to 40 GB together.
- Deploys listen on a unix socket, not a port. The `/d/<id>/predict` route
  needs the owner's or the admin's token (same lockout as `/mcp`), forwards only
  the body (20 MB at most) and a checked threshold, and caps the answer at 32 MB.
- Job logs are capped at 20 MB each.
- Known gap: if the CLI and the server write `tokens.json` at the same instant,
  one write can overwrite the other, because there is no file lock yet.
- Known gap: the image quota is checked before a prediction and charged after,
  so parallel requests can pass it by a few images.
- Known gap: the VRAM cap inside a container is cooperative; a job that ignores
  the fraction is stopped by the watchdog, not prevented.
