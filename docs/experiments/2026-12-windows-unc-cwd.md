# Windows script working directories on a network share

At `45f9522`, a script could exit successfully after running in the
Windows directory instead of its requested or inherited UNC directory.
Both hosted images (Windows Server 2022 and 2025) gave the same result.

## Method

The [explicit-directory probe](https://github.com/bhilton/remote-agent/actions/runs/52865670105)
created a local temporary directory and checked a marker file through both
the drive path and the existing loopback administrative share. The
[inherited-directory probe](https://github.com/bhilton/remote-agent/actions/runs/52866105487)
also started the agent in the UNC directory, verified the startup directory
through the API and omitted the command's working directory. A local
override controlled for the agent's startup directory.

For each case the acceptance harness submitted a native program reporting
its working directory and a script printing the result of `cd`, checking
the marker by relative name and exiting with code zero. It also launched
both directly outside the agent with the same shell flags and a local
batch file. No share settings changed. The script made no relative writes.

## Observations

| Effective starting directory | Native executable | Batch script |
| --- | --- | --- |
| Explicit drive path | Marker found | Marker found |
| Explicit UNC path | Marker found | Windows directory, marker absent |
| UNC inherited from the agent | Marker found | Windows directory, marker absent |
| Drive path overriding UNC | Marker found | Marker found |

The shell reported the supplied UNC path on stderr and warned that it
was defaulting to the Windows directory. The first script command
already saw `C:\Windows`. All commands exited zero, including the
standalone controls. The warning did not change the script's exit code.

At `45f9522`, the API allowed an absolute working directory and
inheritance when omitted. The process record described the request
and could not verify the directory the program used. Windows
[CreateProcessW](https://learn.microsoft.com/windows/win32/api/processthreadsapi/nf-processthreadsapi-createprocessw)
accepts UNC current directories. The fallback occurs in the system
command interpreter selected for scripts by [ADR 0017](../adr/0017-commands-as-script-or-argument-list.md).
These first probes covered ordinary UNC paths on the two hosted images.
The results here and below leave Windows 10 and other interpreters
unverified.

## Extended paths

The [path comparison](https://github.com/bhilton/remote-agent/actions/runs/52867737415)
used the same marker and commands on both images. All eight spellings
were accessible before launch. The native program found the marker in
all 32 launches. Of the 32 batch launches, only the four ordinary drive
paths found it. The remaining 28 ran in the Windows directory and exited
zero, both through the agent and outside it.

| Path spelling | Batch script |
| --- | --- |
| Ordinary drive path | Marker found |
| Extended drive (`\\?\C:\`) or device drive (`\\.\C:\`) | Marker absent |
| Volume GUID (`\\?\Volume{…}\`) | Marker absent |
| UNC with backslashes or forward slashes | Marker absent |
| Extended UNC (`\\?\UNC\`) or device UNC (`\\.\UNC\`) | Marker absent |

## Current script behavior

For PROC-10, the [API](../../api/openapi.yaml) follows
[ADR 0017](../adr/0017-commands-as-script-or-argument-list.md#decision)
and requires an ordinary absolute drive-letter directory for Windows scripts.
[TestScriptWorkingDirectory](../../internal/runner/platform_windows_test.go)
checks the path spellings.
[TestWindowsScriptWorkingDirectory](../../acceptance/process_script_windows_test.go)
checks that explicit UNC and extended drive paths yield
[`start_failed`](../adr/0027-start-requests.md) without running the script.
When the loopback share is accessible, it also checks the same failure
for inherited UNC, a successful drive override and a native `argv`
program running in the requested UNC directory.
