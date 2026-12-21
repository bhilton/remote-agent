# M7.19 needs an elevated, disposable Windows host. Leave any remaining
# files and junctions to runner disposal so teardown never walks a redirected tree.
$ErrorActionPreference = 'Stop'
if (!$IsWindows -or $env:M719_RUNNER -ne 'github-hosted') {
    throw 'Requires a GitHub-hosted Windows runner'
}

$base = Join-Path $env:RUNNER_TEMP "m719-$([guid]::NewGuid())"
$work = Join-Path $base 'work'
$outside = Join-Path $base 'outside'
$mount = Join-Path $work 'mount'
$image = Join-Path $base 'fixture.vhdx'
$scriptPath = Join-Path $base 'diskpart.txt'

function Get-FixtureVolume {
    $volumes = @(Get-DiskImage -ImagePath $image | Get-Disk | Get-Partition | Get-Volume)
    if ($volumes.Count -ne 1 -or $volumes[0].FileSystem -ne 'NTFS') {
        throw 'Expected exactly one NTFS volume on the test image'
    }
    $guid = $volumes[0].Path
    $actual = mountvol.exe "$mount\" /L
    if ($LASTEXITCODE -ne 0 -or $guid -notmatch '^\\\\\?\\Volume\{[0-9a-f-]{36}\}\\$' -or
            ($actual -join '').Trim() -ne $guid) {
        throw "Mount $actual does not identify the test volume $guid"
    }
    Write-Host "Verified $mount on $guid"
    return $guid
}

$verified = $null
New-Item -ItemType Directory -Path $base | Out-Null
try {
    New-Item -ItemType Directory -Path $work, $outside, $mount | Out-Null
    Set-Content -LiteralPath "$outside\sentinel" -Value keep -NoNewline
    New-Item -ItemType Junction -Path "$work\junction" -Target $outside | Out-Null
    # Create a valid junction first so its eventual failure is unambiguous.
    $missing = New-Item -ItemType Directory -Path "$base\missing"
    New-Item -ItemType Junction -Path "$work\dangling" -Target $missing.FullName | Out-Null
    [IO.Directory]::Delete($missing.FullName)

    # Keep DiskPart focused on the image it creates. An error stops the
    # script before any subsequent command can act on another disk.
    @"
create vdisk file="$image" maximum=128 type=expandable
select vdisk file="$image"
attach vdisk
create partition primary
format fs=ntfs quick
assign mount="$mount"
"@ | Set-Content -LiteralPath $scriptPath -Encoding ascii
    diskpart.exe /s $scriptPath
    if ($LASTEXITCODE -ne 0) { throw "DiskPart exited with $LASTEXITCODE" }

    $verified = Get-FixtureVolume
    $env:M719_MOUNT_VOLUME = $verified
    Set-Content -LiteralPath "$mount\sentinel" -Value mounted -NoNewline
    New-Item -ItemType Junction -Path "$work\via-mount" -Target $mount | Out-Null
    $env:M719_MOUNT_FIXTURE = $base
    $env:M719_REMOVE_JUNCTIONS = '1'
    $output = go test -count=1 -v -run '^TestTraversalMounts$' ./internal/files
    $output
    if ($LASTEXITCODE -ne 0 -or !($output -match '^--- PASS: TestTraversalMounts \(') -or
            !($output -match 'M719 child junction removals complete$')) {
        throw 'TestTraversalMounts did not complete the junction removal probe'
    }
} finally {
    if ([IO.File]::Exists($image) -and (Get-DiskImage -ImagePath $image).Attached) {
        try {
            # Even a failed setup may have assigned the folder. Only remove
            # the association if it still belongs to this image.
            if ($verified -or ([IO.File]::GetAttributes($mount) -band [IO.FileAttributes]::ReparsePoint)) {
                $volume = Get-FixtureVolume
                if ($verified -and $volume -ne $verified) { throw 'Test volume changed' }
                mountvol.exe "$mount\" /D
                if ($LASTEXITCODE -ne 0) { throw "mountvol /D exited with $LASTEXITCODE" }
            }
        } finally {
            Dismount-DiskImage -ImagePath $image | Out-Null
        }
    } elseif ($verified) {
        throw 'Test image disappeared or detached during probe'
    }
}
