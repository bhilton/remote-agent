# Directory traversal before in-place cleanup

M7.19, 2026-12-18. FILE-5, PLAT-1 and PLAT-2. See
[ADR 0032](../adr/0032-file-access.md) and [Q90](../design.md#resolved).

**M7.20 remains on hold.** Safe traversal and Windows 10 junction and
mount checks remain prerequisites for in-place cleanup. The hosted
Windows Server probes removed only junctions with known targets.
[TestRefusedDirectoryOptions](../../acceptance/file_tree_test.go)
checks that `POST /v1/files/mkdir` rejects `clean` even when false
with 400 `invalid_request` and creates no directories.

## What was tested

The [test fixture](../../internal/files/traversal_test.go) models one
controller with a stable workspace. It uses fixed names below a trusted
temporary parent. A sibling holds a sentinel. The negative control on
macOS used `os.Stat` and `IsDir` at each step. It accepted a linked
workspace, a path through that link to a real directory and a child link.
A dangling link looked absent. Treating that result as permission to
create a directory would lose the distinction between a link and a free name.

The probes allow a real nested directory and stop at the first unresolved
component, file or redirect. The fixture checks each child symlink with
`Lstat`, removes just that link and verifies the external sentinel. A
linked workspace remains untouched. Windows can skip symlink creation
when the account lacks the privilege. Its junction case runs separately.

Root tests run only `CleanPath` and `isRoot`. They include a path
ending in `..` that cleans to a root and, on Windows, drive, UNC share,
extended and volume GUID spellings. No removal routine receives a live
root. This check alone cannot see a filesystem mounted on a subdirectory.

## Ubuntu 24.04.5 ARM64

Three consecutive runs as an ordinary user in a plain Lima guest with kernel
`6.8.0-147-generic` passed. The [Linux probe](../../internal/files/traversal_linux_test.go)
opens each directory relative to its parent with
[`openat2`](https://man7.org/linux/man-pages/man2/openat2.2.html).
`RESOLVE_BENEATH | RESOLVE_NO_SYMLINKS | RESOLVE_NO_XDEV` constrains
lookup. A separate `statx` observation checks the reported mount ID,
device and inode to establish what the fixture actually mounted.

| Entry | Device | Mount ID | Inode | Result |
| --- | --- | --- | --- | --- |
| Workspace | 253:1 | 60 | 262681 | Parent |
| External source | 253:1 | 60 | 262695 | Sentinel kept |
| Bind of external source | 253:1 | 369 | 262695 | `EXDEV` |
| tmpfs | 0:45 | 370 | 1 | `EXDEV` |

Comparing device numbers would have admitted the bind mount. Both opens
failed before listing entries. Removing only `RESOLVE_NO_XDEV` in a
temporary build allowed both opens and failed both assertions. Neither
build enumerated the mounted trees. The mounts disappeared with the private
namespace. The outer process verified the sentinel again and removed the
empty mount directories. The privileged mount fixture has not run on x86-64.

### Reproduction

From the checkout root, run the ordinary traversal cases and the
junction decoder tests on each target. A skipped mount test provides
no evidence about that fixture.

```sh
go test -count=1 -v ./internal/files -run '^Test(Traversal|MountSubstitute|ChildJunctionTarget)'
```

For the Linux mount case, build from the checkout root. Adjust `GOARCH`
for x86-64.

```sh
build=$(mktemp -d)
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go test -c -o "$build/files.test" ./internal/files
```

Copy `$build/files.test` to a disposable guest. In the guest, from the directory containing
`files.test`, run as a non-root user with sudo access. Only the mount
setup needs elevated privileges.

```sh
set -eu
base=$(mktemp -d /var/tmp/m719.XXXXXXXX)
install -m 700 ./files.test "$base/files.test"
mkdir -p "$base/work/bind" "$base/work/tmpfs" "$base/outside"
printf keep > "$base/outside/sentinel"
sudo unshare --mount --propagation private sh -eu -c '
  base=$1
  mount --bind "$base/outside" "$base/work/bind"
  mount -t tmpfs -o size=1m tmpfs "$base/work/tmpfs"
  exec setpriv --reuid="$2" --regid="$3" --clear-groups \
    env M719_MOUNT_FIXTURE="$base" "$base/files.test" \
    -test.v -test.count=3 -test.run "^TestTraversal"
' sh "$base" "$(id -u)" "$(id -g)"
test "$(cat "$base/outside/sentinel")" = keep
rmdir "$base/work/bind" "$base/work/tmpfs" "$base/work"
unlink "$base/outside/sentinel"
unlink "$base/files.test"
rmdir "$base/outside" "$base"
```

## macOS ARM64

On macOS 27.3 the [Darwin probe](../../internal/files/traversal_darwin_test.go)
uses `openat` with `O_DIRECTORY | O_NOFOLLOW` and compares `fstatfs`
filesystem IDs before reading entries. Ordinary directories and the link
cases passed. Read-only observations with BSD `stat -f '%d'` and GNU
`stat -f -c '%i'` showed the same device number for `/`, `/private`
and `/System/Volumes/Data`. The filesystem ID for `/` differed from the
other two. A strict walk from the root could refuse ordinary temporary
paths. Equal IDs do not establish that every same-filesystem redirect
is safe. This best-effort target has no verified fallback for that case.

## Windows x86-64

The [Windows probe](../../internal/files/traversal_windows_test.go) uses
[FindFirstFile](https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-findfirstfilew)
on literal fixture names without trailing separators. It checks
`FILE_ATTRIBUTE_REPARSE_POINT` before accepting the directory bit.
A real `mklink /J` fixture must report `IO_REPARSE_TAG_MOUNT_POINT`
and stop the walk at the junction. Fixture teardown removes only the
known junction and checks the outside sentinel. Microsoft also documents
[this tag for mounted folders](https://learn.microsoft.com/en-us/windows/win32/fileio/determining-whether-a-directory-is-a-volume-mount-point).
The tag alone cannot authorize unlinking. An unknown tag or failed
lookup must stop the walk too.

### Hosted Windows Server fixture

The [CI script](../../.github/scripts/traversal.ps1) creates ordinary
and dangling junctions beside a mounted NTFS volume in a fresh runner
directory. It uses a dedicated expandable 128 MiB VHDX. Before writing
the volume sentinel and again before unmounting, it compares the volume
identified through the image with the mount association from `mountvol`.
The Go test checks both sentinels and the exact component
where traversal stopped. It logs the volume query result for each
entry. CI requires the named test to pass because an empty selection
or a skipped test also exits successfully.

On 2026-12-20, `TestTraversalMounts` passed at `0517e77` on hosted
[Windows Server 2022](https://github.com/bhilton/remote-agent/actions/runs/50632024670/job/156234082749)
and [Windows Server 2025](https://github.com/bhilton/remote-agent/actions/runs/50632024670/job/156232761164).
The first Server 2022 job stopped before this step on the
[concurrent stop failure](https://github.com/bhilton/remote-agent/issues/77).
The rerun used the same revision.

| Entry | Attributes | Reparse tag | `GetVolumeNameForVolumeMountPoint` |
| --- | --- | --- | --- |
| Junction to an existing directory | `0x410` | `0xa0000003` | Invalid parameter |
| Dangling junction | `0x410` | `0xa0000003` | Invalid parameter |
| Mounted NTFS folder | `0x410` | `0xa0000003` | Matched the image volume GUID |

Both runners stopped at the redirect when it was the requested
directory, an ancestor or a child. Both sentinels and each mount
association survived. These observations support refusing descent.
They do not establish a positive way to identify a removable child
junction when a volume lookup fails.

### Reading the junction target

Open the final entry with `FILE_FLAG_OPEN_REPARSE_POINT` and
`FILE_FLAG_BACKUP_SEMANTICS` so the [handle](https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-createfilew)
refers to the redirect itself. Use
[`FSCTL_GET_REPARSE_POINT`](https://learn.microsoft.com/en-us/windows/win32/api/winioctl/ni-winioctl-fsctl_get_reparse_point)
to read its [substitute name](https://learn.microsoft.com/en-us/windows-hardware/drivers/ddi/ntifs/ns-ntifs-_reparse_data_buffer).
The display name can differ. The [decoder tests](../../internal/files/junction_probe_test.go)
cover both name orders, misleading display names, truncated buffers,
invalid ranges and malformed UTF-16.

Compare each substitute name with the known fixture target, ignoring
case. A fourth entry, `via-mount`, is a junction to the mounted folder.
Reading the same sentinel through both names checks that they reach
the same data. Reading each entry separately tests whether Windows
preserves the distinction between them.

On 2026-12-20, revision `6d8e5a2` gave the same results on
[Windows Server 2022](https://github.com/bhilton/remote-agent/actions/runs/50634340015/job/156240089186)
and [Windows Server 2025](https://github.com/bhilton/remote-agent/actions/runs/50634340015/job/156240089245).
The table abbreviates the temporary directory and each image's GUID.

| Entry | Substitute name | Volume query |
| --- | --- | --- |
| Ordinary junction | `\??\D:\…\outside` | Invalid parameter |
| Dangling junction | `\??\D:\…\missing` | Invalid parameter |
| Junction to the mounted folder | `\??\D:\…\work\mount` | Invalid parameter |
| Mounted folder | `\??\Volume{GUID}\` | Matched the image volume GUID |

All four entries shared tag `0xa0000003`. The walk stopped at each
entry in all three positions. Both sentinels and the mount association
survived. The drive path positively distinguished these junctions even
when the target was missing or led to another volume.

### Removing known child junctions

The hosted script sets `M719_REMOVE_JUNCTIONS=1` and requires both a
completion message and a passing test. Without that opt-in the probe
only reads the fixture. Removal also requires `M719_RUNNER=github-hosted`.

Before the first removal, all traversal and target checks must pass.
Each of the three known child junctions must have the directory and
reparse attributes, the mount-point tag and an exact, case-sensitive
match to the expected native substitute. The fixture accepts only drive
paths below the root with letters, digits, underscores and hyphens in
each component. The mounted folder's own substitute must fail this test.
The mounted folder is also excluded from the list of removal calls.

Call [`RemoveDirectoryW`](https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-removedirectoryw)
once on each child name. After each call, require `FindFirstFile` to
report `ERROR_FILE_NOT_FOUND` for that entry and the missing target.
Following the dangling junction would report absence even before removal.
Check both sentinels through their direct paths and compare the mounted
volume GUID with the image volume before continuing. Stop at the first
failure. The script checks the mount association again before teardown.

On 2026-12-21 UTC, revision `b4fab00` passed on
[Windows Server 2022](https://github.com/bhilton/remote-agent/actions/runs/50734938087/job/156557032072)
and [Windows Server 2025](https://github.com/bhilton/remote-agent/actions/runs/50734938087/job/156557032115).
Both runners removed the ordinary junction, the dangling junction and
the junction to the mounted folder in that order. After each removal
the child name was gone, the missing target remained absent, both
sentinels retained their contents and the same volume remained mounted.
The script independently confirmed that association before teardown.
This supports single-entry removal for these known junctions. Identifying
an arbitrary child without advance knowledge of its target remains open.

### Windows 10 checks

On a disposable Windows 10 system, compare an ordinary junction,
a dangling junction, a separately mounted test volume and a junction
to that mount under the same parent. Compare the raw substitute names.
Test each as the requested directory, an ancestor and a child.
Verify the association with the volume independently before and after.
Require positive identification before removing a child junction.
A failed volume query cannot establish that it is a junction. Include
real drive and share aliases, unsupported reparse points, restricted
accounts and the service account. Use only the pure root predicate on
live roots. Hosted Windows CI cannot settle these target checks.

## Boundary of the result

The test walk reopens names under stationary fixtures. It gives no
protection against replacement between checks. Before enabling cleanup,
walk every existing prefix of the cleaned absolute path from a known
anchor, including prefixes of missing destinations. Stop before any
creation or descent through a redirect, mount or uncertain lookup.
Keep the verified parent for subsequent operations where the OS supports
it. Never fall back to recursive removal when a check is unavailable.
The controller still excludes writers throughout preparation. This
experiment does not measure recursive deletion, ACL preservation or
recovery after a lost response.
