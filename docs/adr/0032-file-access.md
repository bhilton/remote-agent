# 0032. Files are named by absolute paths and read by offset

- **Status:** accepted
- **Date:** 2026-12-07

## Context
The agent must create, read, replace and delete files on the machine it runs
on (FILE-1), deliver very large files in a way that can be resumed (FILE-2),
list directories, delete trees and let a client pull a tree (FILE-3), and
deliver a directory as one archive (FILE-4). Uploads are normally small.

Captured output is already read by the query parameter `offset`
([ADR 0028](0028-output-by-offset.md)), and that record left two points to
this one: whether file content is read the same way, and whether the `Range`
header is honored too (Q48).

The paths come from a remote client, and the agent acts with the rights of
its account. Authentication is the only boundary
([ADR 0007](0007-every-authenticated-client-has-full-access.md)): a client
that is let in can run any command, and so can already read and write
whatever the account can.

On Windows a file that a program holds open cannot be renamed or removed by
its owner, unless the program that holds it opened it with all three sharing
rights. Go's `os.Open` asks for two of them.

## Decision
**Paths.** Every file operation takes one query parameter `path`, an absolute
path in the form of the agent's operating system. A relative path is refused
with status 400, because the agent's working directory means nothing to a
client. There is no configured list of allowed or forbidden paths. The agent
refuses removal when the cleaned path is its own parent, such as `/` or
a drive root. This lexical check cannot identify a mounted volume below
that root.

Before access, the agent cleans the path lexically using the target's
rules (Q84). It removes redundant separators and `.`, processes `..` before
any symbolic link traversal and uses the target's path separator. A reply
reports the cleaned path. Equivalent spellings need not match the original
request byte for byte, and a cleaned path does not establish file identity.
The first controller checks replies against target spellings and saves the
original request spelling for resume so a change of controller OS cannot
reinterpret the path.

**Workspace preparation (FILE-5).** The controller owns exclusive access
to the assigned workspace during preparation. It stops writers and keeps
other work out until cleanup and staging have finished. The agent keeps no
persistent workspace locks or leases. A directory creation result establishes
what happened at creation time and grants no ongoing ownership.

**Directory creation (Q90, FILE-5).** `POST /v1/files/mkdir` creates
missing parents. The shipped API accepts only the boolean `exclusive` in
the optional JSON object. It defaults to false. A successful request
returns directory metadata and status 201 for creation or 200 for reuse.

- With `exclusive` false, keep existing contents. An omitted body and `{}`
  both select this behavior.
- With `exclusive` true, create the final component in one exclusive filesystem
  operation. Any existing entry there, including a dangling link, causes
  409 `already_exists`. A preceding existence check cannot decide which
  concurrent creator wins. After a lost response, a conflict alone cannot
  establish who created the directory.

**In-place cleanup (accepted, on hold for M7.20).** The shipped API
rejects `clean` even when false. Safe traversal and Windows 10 junction
and mount checks remain prerequisites
([M7.19](../experiments/2026-12-directory-traversal.md)).
The accepted design adds a boolean `clean`, false by default. Reject
both options true with 400 `invalid_request` before changing the
filesystem.

With `clean`, create a missing directory normally or empty an existing
one in place, including hidden entries and nested trees. Preserve the
directory object, owner, group, permission bits and access control list.
Timestamps can change. Refuse a regular file with 409 `not_a_directory`.
Refuse filesystem roots and linked roots. Remove child links without
traversing their targets. Refuse unsafe redirections and mount crossings
before entering them.

Parent creation and partial removal can survive failure. Stop on the first
cleanup error and report it. A controller may retry a confirmed failure
while it still controls the cleanup phase. After a lost response, keep the
path out of use until the original cleanup is known to have ended. Even
an empty listing cannot rule out an outstanding removal. Never replay
cleanup as part of an upload retry.

**Reading.** `GET /v1/files/content` returns the bytes of a regular file from
`offset` on, as `application/octet-stream`. A client resumes a broken
download by asking again with `offset` set to the number of bytes it has.
For a plain read the size observed at open bounds the response (Q82).
Appends cannot extend it, but an in-place rewrite can change unread bytes.
The caller must keep the source stable across reads and retries when
the download must represent one revision.

With `follow=true` the response stays open and carries bytes as they are
appended. A file has no known end, so the response never ends normally.
It breaks on detected truncation or rewrite, or when the path no longer
names the open file. To follow rotation use
[`/v1/follow`](0033-following-files.md).

**The `Range` header.** A plain read also honors `Range` with one range of
bytes, and answers with status 206 and `Content-Range`. Every answer of a
plain read carries `Accept-Ranges: bytes`. Several ranges in one request and
a range that cannot be read as one are refused with status 400; a range past
the end is status 416 with the code `offset_out_of_range` and
`Content-Range: bytes */<size>`. `Range` cannot be combined with `offset` or
`follow`. A unit other than bytes is ignored, as HTTP asks.

**Writing.** `PUT /v1/files/content` creates or replaces a file with the
request body. The agent writes the body to a temporary file in the same
directory, flushes it to disk and renames it to the path.
A reader finds the old file or the new one, never a part.
Failure before the rename leaves the destination unchanged. After the
rename, the metadata lookup can fail or the reply can be lost (Q83).
Retry only with identical bytes and options while controlling the
destination, since a retry replaces any intervening write. A retry can
return 200 after the first attempt created the file.

Keep temporary names short so even a destination at the filesystem's
name limit can be uploaded. On Unix use `.0-upload-<random>` or
`.1-upload-<random>`. On Windows use a digit (0 or 1), seven random
uppercase base32 characters and `.UPL`. This fits the 8.3 format so
Windows need not generate a second name that could expose the upload.

Choose the digit before creating the file. For a missing destination,
avoid its leading digit after ignoring leading dots and spaces. For a
dangling link, follow the chain to avoid the missing target's digit.
Otherwise even an empty temporary file could appear through the link.
Exclusive creation protects existing entries, including the link itself.
The controller must keep the destination and link chain stable during
the upload.

The optional `mode` sets the permission bits. Without it a replaced file
keeps its bits and a
new file gets 0644. The answer is 201 for a new file and 200 for a replaced
one, and holds the SHA-256 checksum of what was written. A client can
compare it with the checksum of the content it sent.

**Upload parents (Q91, FILE-1).** By default the destination directory must
exist. With the boolean query parameter `create_parents=true`, the agent
creates missing parents in the same PUT using ordinary mkdir semantics.
Validate the path and options before creating directories. Preserve existing
directories and their contents. The upload mode applies only to the file.
The 201 or 200 result describes file creation or replacement, respectively.

A failed upload may leave created directories behind. Removing them could
interfere with another upload sharing that parent. The file replacement
guarantee still applies. Clients omit the parameter when false so agents
without this option continue to accept ordinary uploads.

An upload to a path that is a symbolic link replaces the link with the
uploaded file, as a file that is moved to the path would. The file that the
link led to is not touched. What the link led to decides what the new file
keeps, as for any replaced file: its permission bits, and its owner and
group as described below. A link that leads to nothing is replaced by a new
file, and the answer is 201 as for any new file. A link that leads to a
directory is refused like a directory, with status 409 and the code
`not_a_file`.

A file that replaces another keeps the owner and the group of the file it
replaces, on systems that have them, as far as the agent's account may set
them: both when the agent runs as the administrator, otherwise the group
when the account is a member of it. What it may not set is that of the
agent's account. Nothing else of the replaced file is kept. Its other hard
links keep the old content, and its extended attributes, its access control
list and its security label are those of a new file in that directory. On
Windows the file has the owner and the access control list of a new file in
that directory.

**Describing and listing.** `GET /v1/files/stat` describes what a path names
and follows symbolic links. `GET /v1/files/list` lists a directory, with
`recursive` at every depth. A listing holds every entry; a client that
wants some of them picks them by name itself. A listing reports symbolic
links and does not follow them, so it ends on a tree with a link to itself.
A directory comes before what is in it, and the entries of one directory are
in the order of their names. A directory that cannot be read inside a
recursive listing is reported with an `error` instead of failing the whole
listing.

**Checksum.** `GET /v1/files/checksum` returns the SHA-256 checksum of a
file. The agent computes it on request and stores nothing. Keep verification
optional for downloads (Q80). FILE-2 requires resume, so a client can fetch
only the missing bytes without making the target read the prefix again.
Size and modification time can miss a replacement with matching metadata.
For stronger verification of a stable source, compare the complete local
file, including any retained bytes, with a separate remote checksum.

**Deleting.** `DELETE /v1/files` removes a file, a symbolic link or an empty
directory. With `recursive=true` it removes a directory with everything in
it. Without it a directory that holds something is refused with status 409
and the code `directory_not_empty`.

**Directory uploads (Q92).** The controller composes occasional tree
uploads from directory creation and individual file uploads. It preserves
relative paths, creates empty directories explicitly and waits for all
required transfers to succeed before launch. Defer both a native archive
upload and a dedicated supported client helper. FILE-3 and FILE-4 cover
downloads independently.

**Archive.** `GET /v1/files/archive` returns a directory tree as one
uncompressed tar stream, `application/x-tar`, with names relative to the
directory. It holds directories, regular files and symbolic links as links;
owners are left out. An archive cannot be resumed. A client that needs to
resume pulls the tree file by file from a recursive listing (Q33).

**Archive selection (Q95, FILE-4).** A controller can collect a logs
directory, named results and pattern matches in one request. The optional
query parameters `include` and `exclude` can each occur more than once.
Omitting both returns the whole tree.

- Match case-sensitive names relative to the archive root, using `/` on
  every platform. Within a component, `*`, `?` and character classes match
  as in file globs. A whole `**` component matches zero or more components,
  so `**/*.log` includes top-level logs.
- A directory name alone selects its entry. `logs/**` selects the directory
  and its descendants, including empty directories. Preserve relative
  paths without adding unselected parent headers. Follow a symlink
  naming the archive root. Store selected child links as links without
  traversing them.
- Any include can select an entry. With no includes, start with all
  entries. Exclusions win. Prune excluded directories and emit overlapping
  matches only once. Do not open excluded file contents.
- Reject empty, malformed, absolute or parent-traversing patterns with
  400 `invalid_request` before streaming. Reject drive prefixes, NUL,
  backslashes and empty, `.` or `..` components on all platforms.
  Treating a backslash as a glob escape could silently turn a Windows
  separator into a different selector. Match against archive names.
  Never open a pattern as a filesystem path.
- A missing root remains 404 `file_not_found`. No matches under an
  existing directory yields a valid empty tar. A literal include can
  also match nothing. The framework checks required members because
  optional artifacts depend on the test outcome.

A read failure for a selected file or a directory needed for selection
aborts the response. After streaming starts, an incomplete transfer signals
failure. The archive is not a snapshot. An entry that disappears during
traversal may be absent even from a complete archive. Finish writing the
artifacts before collection and verify required names before cleanup.

**Errors.** Nothing at the path is 404 `file_not_found`. What the operating
system refuses for lack of rights is 403 `permission_denied`. The wrong kind
of thing is 409 `not_a_file` or `not_a_directory`. A path that leads through
a file is `not_a_directory` on Unix and `file_not_found` on Windows, which
does not tell that case from a missing directory. A file that another
program holds in a way that forbids the operation, which happens on Windows,
is 409 `file_in_use`.

**Holding files.** The agent opens every file it reads with all three
sharing rights on Windows (`internal/files.Open`), so that the owner of a
file can still rename and remove it while the agent delivers it.

## Alternatives considered
- **List and download each selected file (Q95).** This allows individual
  resume, but needs a listing and a request per file for a common mix of
  logs and results. Filtering the tar keeps a single transfer. Large dumps
  can still be excluded and fetched by offset.
- **Native archive ingestion or a supported tree helper (Q92).** Directory
  uploads are uncommon. The [staging trial](../experiments/2026-12-framework-staging.md)
  found a large benefit for 1,000 small files using a trusted tar and a
  tracked system extractor. That option depends on target tools and has
  different failure semantics. Revisit native ingestion if a real workload
  exceeds its setup budget without a suitable extractor, or a client helper
  if callers repeatedly implement the same traversal.
- **Always issue mkdir before PUT.** Nested destinations with missing
  parents are common. Handling them in the upload saves a round trip and
  uses the target's path rules. Keeping creation opt-in also lets callers
  detect a missing workspace.
- **A separate empty operation.** The common setup needs an empty directory
  whether or not the path already exists. A single mkdir request handles
  both. No workload requires failure when the directory is absent.
- **Remove and recreate.** This can lose provisioned access permissions
  and leaves an interval when the directory is absent.
- **List and delete each child from the controller.** This costs one
  removal request per child and opening the listing follows a linked root.
- **Persistent workspace locks or leases.** These would require recovery
  rules for a disconnected controller and would not exclude local programs
  writing directly to the directory. The controller already assigns the
  workspace and coordinates its writers.
- **Upload request IDs or conditional writes (Q83).** The caller
  reserves the destination and can resend the same bytes. This needs
  neither persistent upload records nor a comparison with the previous
  contents to coordinate concurrent writers.
- **A snapshot for each read (Q82).** A snapshot would still need to
  survive across requests to cover resume. Copying a large dump costs
  another full read and space for a second copy. FILE-2 requires resume
  and allows a caller to arrange a stable source.
- **Hashing during delivery (Q80).** This saves a read on an uninterrupted
  download, but a digest of a resumed response covers only the suffix.
  Checking the whole source would still require reading the prefix or
  maintaining additional state.
- **Progress frames during checksum calculation (Q80).** An intermediary
  can close a silent connection even with a long client timeout. Progress
  could keep it open but would still cost a full read. Reconsider framing
  if a deployment needs verified transfers across such a link. The first
  controller keeps the complete partial for an explicit verification retry
  to avoid repeating expensive reads automatically (ADR 0045).
- **A list of allowed directories.** It would protect against a mistaken
  path, not against a client, because a client can run a command that does
  the same. It would be a setting that every installation has to get right
  before logs can be read from where a test happens to write them. Whether
  the agent must refuse anything at all is Q4; a list can be added without
  changing the API.
- **`Range` only, without `offset`.** Rejected in ADR 0028 for followed
  reads, and a second way to read for files alone would break LOG-2.
- **`offset` only, without `Range`.** Simplest. A download of a crash dump
  with an ordinary tool could then not be resumed without that tool knowing
  this API, and FILE-2 is about exactly those files.
- **The standard library's `http.ServeContent`.** It honors ranges, but
  answers with its own error format, supports several ranges with a
  multipart body, and sniffs content types. The agent needs one range and
  its own errors.
- **Uploading in parts with resume.** Uploads are small (FILE-2).
- **A checksum in the upload request, which the agent compares before the
  rename.** Content that was damaged on the way would never land. No
  requirement asks for it. The client can detect a mismatch in the upload
  response and send the file again.
- **A name pattern on a listing.** The agent would send fewer entries. No
  requirement asks for it. Clients can filter the names using their own
  pattern syntax.
- **Writing the file that a symbolic link leads to.** It matches what a
  read of the path does, and a path that is a link by the layout of the
  system keeps that layout. But a client that uploads to a path expects the
  path to hold its upload as a file of its own afterwards, and writing
  through changes a file under another name, one that the request did not
  mention. A client that wants to write through names that file itself.
- **Refusing an upload to a symbolic link.** Nothing unexpected happens,
  but a path that is a link by the layout of the system, as many
  configuration files are, would need extra requests.
- **Writing in place when a file is replaced.** It keeps the owner, the
  hard links and every attribute without further work. A reader would then
  find a part of the new content, and an upload that fails would leave a
  damaged file.
- **Refusing an upload when the owner cannot be kept.** Nothing would change
  without notice. An agent that does not run as the administrator could
  then not replace a file of a group it shares, which it can otherwise
  write.
- **A compressed archive.** Compression costs processor time on the system
  under test, and what is pulled is often compressed already. A client that
  wants compression can ask its transport for it later; nothing in the
  format prevents adding a parameter.
- **A zip archive.** It needs the sizes before the data or a directory at
  the end, and handles links and large files less plainly than tar.
- **A resumable archive.** The tree can change between two requests, so the
  bytes of an archive are not stable. Pulling file by file is resumable and
  needs nothing new.
- **A checksum in every listing.** It would read every file for every
  listing.

## Consequences
- File downloads and captured output both support resume by byte offset.
- A client can make the agent read, replace or remove anything the agent's
  account can. That was already true through commands; it is now also true
  without one. Q4 stays open.
- Recursive removal can cross mount points below the requested path.
  Check the workspace layout before removing a tree.
- An upload needs room for the new content beside the old, and the right to
  create a file in the directory. A file cannot be replaced in a directory
  where the account may write the file but not create one.
- A temporary upload file is left behind when the agent is killed during an
  upload. Its name alone cannot distinguish it from a user file.
- Content that was damaged on the way replaces the file before anyone
  notices. The client that compares the checksum in the answer notices then,
  and uploads again.
- A listing of a large tree is as large as the tree, whatever part of it the
  client wants.
- After an upload to a symbolic link, the file that the link led to still
  has its old content, and whoever reads it by its own path reads that. The
  answer does not say that a link was replaced.
- A path that is a link by the layout of the system, as some configuration
  files are, loses that layout when it is uploaded to. A client that wants
  to keep it uploads to the file that the link leads to.
- A link that leads to a directory cannot be uploaded to. The client
  removes the link first.
- A file that an agent without the administrator's rights replaces can
  change its owner to the agent's account. The answer does not say so; the
  API does not report owners.
- An upload breaks the hard links of the file it replaces: the other names
  keep the old content.
- A file that is truncated while it is read plainly makes the response end
  short, which the client sees as a broken response.
- A required read failure interrupts the archive. Excluding an unreadable
  file permits collection of the remaining entries. A broad pattern may
  still require visiting every directory.
- On Windows 10 builds where a removed file keeps its name until the last
  handle is closed, a file that the agent is delivering blocks its name for
  as long as the delivery takes. The hosted Windows machine does not behave
  that way, and this was not measured on Windows 10 (Q54).
