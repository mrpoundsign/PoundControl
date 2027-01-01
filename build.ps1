# PoundControl Build Script (PowerShell)
# Builds the native Blood Desktop Studio GUI (blood/pc-desktop), the slim Go
# Windows Guided Setup Installer (cmd/installer), example WASI WASM plugins,
# and Android/Wear OS Companion APKs.
#
# Usage:
#   .\build.ps1                    # Run lint, tests, and build Blood Desktop Studio GUI
#   .\build.ps1 -Target gui        # Build Blood Desktop Studio GUI -> build\bin\PoundControl-blood.exe & poundcontrol.exe
#   .\build.ps1 -Target installer  # Pack Blood binary into Go Setup Installer -> build\bin\PoundControl-Setup.exe
#   .\build.ps1 -Target wasm       # Build example WebAssembly plugins (WASI reactor) -> build\bin\pomodoro.wasm
#   .\build.ps1 -Target android    # Test & build Android & Wear OS Companion APKs -> build\bin\*.apk
#   .\build.ps1 -Target test       # Run Go installer tests + Blood check & tests
#   .\build.ps1 -Target screenshots        # Generate isolated Blood docshots -> docs\screenshots\
#   .\build.ps1 -Target screenshots-mobile # Generate isolated Wear OS docshots -> docs\screenshots\
#   .\build.ps1 -Target lint       # Run Go installer lint + Blood lint
#   .\build.ps1 -Target clean      # Clean build artifacts

param(
    [ValidateSet("all", "gui", "installer", "wasm", "android", "test", "screenshots", "screenshots-mobile", "lint", "clean")]
    [string]$Target = "all"
)

$ErrorActionPreference = "Stop"

function Find-Tool($name, $fallbackPaths) {
    $cmd = Get-Command $name -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }
    foreach ($p in $fallbackPaths) {
        if ($p -and (Test-Path $p)) { return $p }
    }
    return $null
}

# Refresh PATH with User & Machine environment variables
$userPath = [System.Environment]::GetEnvironmentVariable("Path", "User")
$sysPath = [System.Environment]::GetEnvironmentVariable("Path", "Machine")
$env:Path = "$userPath;$sysPath;$env:Path"

$GoExe = Find-Tool "go" @("C:\Program Files\Go\bin\go.exe")
$BloodExe = Find-Tool "blood" @(
    (Join-Path $env:LOCALAPPDATA "Programs\Blood\bin\blood.exe"),
    "C:\Users\mrpou\AppData\Local\Programs\Blood\bin\blood.exe"
)

$BloodDir = Join-Path $PSScriptRoot "blood"
$BuildDir = Join-Path $PSScriptRoot "build"
$BinDir = Join-Path $BuildDir "bin"
if (-not (Test-Path $BuildDir)) { New-Item -ItemType Directory -Path $BuildDir | Out-Null }
if (-not (Test-Path $BinDir)) { New-Item -ItemType Directory -Path $BinDir | Out-Null }

$GoPkgs = @("./cmd/installer/...", "./internal/version/...", "./assets/...")

# Resolve Zig (for Go installer CGo builds)
$wingetZig = Get-ChildItem "$env:LOCALAPPDATA\Microsoft\WinGet\Packages\zig*" -Recurse -Filter "zig.exe" -ErrorAction SilentlyContinue |
    Select-Object -First 1 -ExpandProperty FullName
$ZigExe = Find-Tool "zig" @(
    $wingetZig,
    "C:\Program Files\zig\zig.exe"
)

function Require-Go {
    if (-not $GoExe) {
        Write-Error "Go executable not found. Please install Go or ensure it is in PATH."
    }
}

function Require-Blood {
    if (-not $BloodExe) {
        Write-Error "Blood executable not found. Please install Blood or ensure it is in PATH."
    }
}

function Get-AppVersion {
    if ($env:VERSION) {
        return $env:VERSION.TrimStart('v')
    }
    $verFile = Join-Path $PSScriptRoot "internal\version\version.go"
    if (Test-Path $verFile) {
        $match = Select-String -Path $verFile -Pattern 'Version\s*=\s*"([^"]+)"' | Select-Object -First 1
        if ($match) {
            return $match.Matches[0].Groups[1].Value.TrimStart('v')
        }
    }
    return "0.3.0"
}

function New-WinResSyso {
    param(
        [string]$OutPrefix,
        [string]$ProductName,
        [string]$Description,
        [string]$OriginalFilename
    )
    Require-Go
    $iconPath = Join-Path $PSScriptRoot "assets\icon.png"
    if (-not (Test-Path $iconPath)) { return }

    $ver = Get-AppVersion
    $fileVer = ($ver -split '-')[0]

    & $GoExe tool go-winres simply `
        --arch amd64 `
        --out $OutPrefix `
        --icon $iconPath `
        --manifest gui `
        --product-name $ProductName `
        --file-description $Description `
        --product-version $ver `
        --file-version $fileVer `
        --original-filename $OriginalFilename
    if ($LASTEXITCODE -ne 0) {
        Write-Error "Failed to generate Windows resource (.syso) for $OriginalFilename."
    }
}

function Enable-CGoToolchain {
    if (-not $ZigExe) {
        Write-Warning "Zig compiler not found. Attempting build with default system C compiler..."
        $env:CGO_ENABLED = "1"
        return
    }
    Write-Host "Using Zig C compiler: $ZigExe" -ForegroundColor DarkGray
    $env:CGO_ENABLED = "1"
    $env:CC = "zig cc"
}

function Build-GUI {
    Write-Host "`n==> Building native Blood PoundControl Desktop Studio GUI..." -ForegroundColor Cyan
    $bloodBuildScript = Join-Path $PSScriptRoot "blood\scripts\build-windows.ps1"
    & $bloodBuildScript
    if ($LASTEXITCODE -ne 0) {
        Write-Error "Failed to build PoundControl-blood.exe."
    }
    $bloodExeOut = Join-Path $BinDir "PoundControl-blood.exe"
    $canonExeOut = Join-Path $BinDir "poundcontrol.exe"
    Copy-Item -Force $bloodExeOut $canonExeOut
    Write-Host "[OK] Successfully built $bloodExeOut (and $canonExeOut)" -ForegroundColor Green
}

function Build-Installer {
    Require-Go
    $guiExe = Join-Path $BinDir "PoundControl-blood.exe"
    if ($env:SKIP_BLOOD_BUILD -ne "1" -or -not (Test-Path $guiExe)) {
        Build-GUI
    }

    $appVer = Get-AppVersion
    Write-Host "`n==> Building PoundControl Windows Guided Setup Installer (v$appVer)..." -ForegroundColor Cyan
    Enable-CGoToolchain

    $payloadDir = Join-Path $PSScriptRoot "cmd\installer\payload"
    if (-not (Test-Path $payloadDir)) { New-Item -ItemType Directory -Path $payloadDir | Out-Null }
    $stageDir = Join-Path $BuildDir "installer_payload_stage_win"

    $cleanupPayload = {
        Get-ChildItem -Path $payloadDir -Force | Where-Object { $_.Name -ne "placeholder.txt" } | Remove-Item -Recurse -Force -ErrorAction SilentlyContinue
        Remove-Item $stageDir -Recurse -Force -ErrorAction SilentlyContinue
    }

    $sysoPrefix = Join-Path $PSScriptRoot "cmd\installer\rsrc"
    $sysoPath = "${sysoPrefix}_windows_amd64.syso"
    try {
        & $cleanupPayload
        New-Item -ItemType Directory -Path $stageDir -Force | Out-Null
        Copy-Item $guiExe (Join-Path $stageDir "poundcontrol.exe") -Force
        if (Test-Path (Join-Path $PSScriptRoot "LICENSE")) { Copy-Item (Join-Path $PSScriptRoot "LICENSE") (Join-Path $stageDir "LICENSE") -Force }
        if (Test-Path (Join-Path $PSScriptRoot "README.md")) { Copy-Item (Join-Path $PSScriptRoot "README.md") (Join-Path $stageDir "README.md") -Force }
        & $GoExe run github.com/mrpoundsign/appinstaller/cmd/packpayload -src $stageDir -out (Join-Path $payloadDir "payload.tar.zst")
        if ($LASTEXITCODE -ne 0) {
            Write-Error "Failed to pack compressed installer payload."
        }
        Remove-Item $stageDir -Recurse -Force -ErrorAction SilentlyContinue

        $ldflags = "-s -w -H=windowsgui -extldflags=-Wl,--subsystem,windows -X main.AppVersion=$appVer"

        New-WinResSyso -OutPrefix $sysoPrefix -ProductName "PoundControl Setup" -Description "PoundControl Guided Setup Installer" -OriginalFilename "PoundControl-Setup.exe"

        $setupOut = Join-Path $BinDir "PoundControl-Setup.exe"
        & $GoExe build -trimpath -ldflags="$ldflags" -o $setupOut ./cmd/installer
        if ($LASTEXITCODE -eq 0) {
            Write-Host "[OK] Successfully built $setupOut" -ForegroundColor Green
        } else {
            Write-Error "Failed to build PoundControl-Setup.exe."
        }
    } finally {
        & $cleanupPayload
        Remove-Item $sysoPath -Force -ErrorAction SilentlyContinue
    }
}

function Build-Wasm {
    Require-Go
    Write-Host "`n==> Building example WebAssembly plugins (WASI reactor)..." -ForegroundColor Cyan
    if (-not (Test-Path $BinDir)) { New-Item -ItemType Directory -Path $BinDir | Out-Null }
    $outPath = Join-Path $BinDir "pomodoro.wasm"
    $prevGOOS = $env:GOOS
    $prevGOARCH = $env:GOARCH
    $prevCGO = $env:CGO_ENABLED
    try {
        $env:GOOS = "wasip1"
        $env:GOARCH = "wasm"
        $env:CGO_ENABLED = "0"
        & $GoExe build -buildmode=c-shared -o $outPath ./examples/wasm-pomodoro
        if ($LASTEXITCODE -eq 0) {
            Write-Host "[OK] Successfully built $outPath" -ForegroundColor Green
        } else {
            Write-Error "Failed to build pomodoro.wasm."
        }
    } finally {
        $env:GOOS = $prevGOOS
        $env:GOARCH = $prevGOARCH
        $env:CGO_ENABLED = $prevCGO
    }
}

function Run-Tests {
    Require-Go
    Require-Blood
    Write-Host "`n==> Running Go installer unit tests..." -ForegroundColor Cyan
    Enable-CGoToolchain
    & $GoExe test -count=1 @GoPkgs
    if ($LASTEXITCODE -ne 0) {
        Write-Error "Go installer tests failed."
    }
    Write-Host "[OK] Go installer tests passed!" -ForegroundColor Green

    Write-Host "`n==> Running Blood check & tests..." -ForegroundColor Cyan
    Push-Location $BloodDir
    try {
        & $BloodExe check
        if ($LASTEXITCODE -ne 0) { Write-Error "Blood check failed." }
        & $BloodExe test --timeout 60
        if ($LASTEXITCODE -ne 0) { Write-Error "Blood tests failed." }
    } finally {
        Pop-Location
    }
    Write-Host "[OK] Blood tests passed!" -ForegroundColor Green
}

function Generate-Screenshots {
    Write-Host "`n==> Generating isolated Blood documentation screenshots into docs\screenshots\..." -ForegroundColor Cyan
    $guiExe = Join-Path $BinDir "PoundControl-blood.exe"
    if (-not (Test-Path $guiExe)) {
        Build-GUI
    }
    $shotsDir = Join-Path $PSScriptRoot "docs\screenshots"
    if (-not (Test-Path $shotsDir)) { New-Item -ItemType Directory -Path $shotsDir -Force | Out-Null }
    & $guiExe --screenshot $shotsDir
    if ($LASTEXITCODE -ne 0) {
        Write-Error "Screenshot generation failed."
    }
    $count = (Get-ChildItem -Path $shotsDir -Filter "*.png" -File | Measure-Object).Count
    Write-Host "[OK] Generated $count documentation screenshot(s) in $shotsDir" -ForegroundColor Green
}

function Run-Lint {
    Require-Go
    Require-Blood
    Write-Host "`n==> Verifying Go installer code modernizations (go fix -diff)..." -ForegroundColor Cyan
    Enable-CGoToolchain
    $fixDiff = & $GoExe fix -diff @GoPkgs
    if ($LASTEXITCODE -ne 0) {
        Write-Error "go fix -diff failed."
    }
    if ($fixDiff) {
        Write-Host $fixDiff
        Write-Error "Unfixed code modernization diffs found. Run 'go fix $($GoPkgs -join ' ')' to apply them."
    }
    Write-Host "[OK] Go code modernizations verified!" -ForegroundColor Green

    Write-Host "`n==> Running golangci-lint-v2 on Go installer packages..." -ForegroundColor Cyan
    $linter = Find-Tool "golangci-lint-v2" @(
        (Join-Path $env:USERPROFILE "go\bin\golangci-lint-v2.exe")
    )
    if (-not $linter) {
        Write-Error "golangci-lint-v2 not found in PATH or ~/go/bin."
    }
    & $linter run @GoPkgs
    if ($LASTEXITCODE -ne 0) {
        Write-Error "Go lint checks failed."
    }
    Write-Host "[OK] Go lint passed!" -ForegroundColor Green

    Write-Host "`n==> Running Blood lint..." -ForegroundColor Cyan
    Push-Location $BloodDir
    try {
        & $BloodExe lint
        if ($LASTEXITCODE -ne 0) { Write-Error "Blood lint failed." }
    } finally {
        Pop-Location
    }
    Write-Host "[OK] Blood lint passed!" -ForegroundColor Green
}

function Clean-Artifacts {
    Write-Host "`n==> Cleaning build artifacts..." -ForegroundColor Yellow
    Remove-Item poundcontrol.exe -ErrorAction SilentlyContinue
    if (Test-Path $BuildDir) { Remove-Item $BuildDir -Recurse -Force }
    New-Item -ItemType Directory -Path $BinDir -Force | Out-Null
    if (Test-Path "dist") { Remove-Item "dist" -Recurse -Force }
    Write-Host "[OK] Cleaned." -ForegroundColor Green
}

function Invoke-GradleAndroid {
    param([string[]]$GradleArgs)
    $androidDir = Join-Path $PSScriptRoot "mobile\android"
    $gradlew = Join-Path $androidDir "gradlew.bat"
    if (-not (Test-Path $gradlew)) {
        Write-Error "Gradle wrapper not found at $gradlew."
    }

    $javaHome = $env:JAVA_HOME
    if (-not $javaHome -or -not (Test-Path (Join-Path $javaHome "bin\java.exe"))) {
        $jbr = "C:\Program Files\Android\Android Studio\jbr"
        if (Test-Path (Join-Path $jbr "bin\java.exe")) {
            $javaHome = $jbr
        } else {
            $javaHome = Get-ChildItem "C:\Program Files\Eclipse Adoptium\*", "C:\Program Files\Java\*", "C:\Program Files\Microsoft\jdk*" -Directory -ErrorAction SilentlyContinue |
                Where-Object { Test-Path (Join-Path $_.FullName "bin\java.exe") } |
                Select-Object -First 1 -ExpandProperty FullName
        }
    }
    if (-not $javaHome) {
        Write-Error "JDK not found. Set JAVA_HOME or install Android Studio / JDK 17+."
    }

    $sdkHome = $env:ANDROID_HOME
    if (-not $sdkHome -or -not (Test-Path $sdkHome)) {
        if ($env:ANDROID_SDK_ROOT -and (Test-Path $env:ANDROID_SDK_ROOT)) {
            $sdkHome = $env:ANDROID_SDK_ROOT
        } elseif (Test-Path (Join-Path $env:LOCALAPPDATA "Android\Sdk")) {
            $sdkHome = Join-Path $env:LOCALAPPDATA "Android\Sdk"
        }
    }
    if (-not $sdkHome -or -not (Test-Path $sdkHome)) {
        Write-Error "Android SDK not found. Set ANDROID_HOME or install Android SDK platform tools."
    }

    Write-Host "Using JAVA_HOME=$javaHome" -ForegroundColor DarkGray
    Write-Host "Using ANDROID_HOME=$sdkHome" -ForegroundColor DarkGray

    $prevJava = $env:JAVA_HOME
    $prevAndroid = $env:ANDROID_HOME
    $prevSdkRoot = $env:ANDROID_SDK_ROOT
    try {
        $env:JAVA_HOME = $javaHome
        $env:ANDROID_HOME = $sdkHome
        $env:ANDROID_SDK_ROOT = $sdkHome
        Push-Location $androidDir
        try {
            & $gradlew @GradleArgs
            if ($LASTEXITCODE -ne 0) {
                Write-Error "Gradle task failed ($($GradleArgs -join ' '))."
            }
        } finally {
            Pop-Location
        }
    } finally {
        $env:JAVA_HOME = $prevJava
        $env:ANDROID_HOME = $prevAndroid
        $env:ANDROID_SDK_ROOT = $prevSdkRoot
    }
}

function Generate-MobileScreenshots {
    Write-Host "`n==> Generating isolated Wear OS documentation screenshots into docs\screenshots\..." -ForegroundColor Cyan
    $shotsDir = Join-Path $PSScriptRoot "docs\screenshots"
    if (-not (Test-Path $shotsDir)) { New-Item -ItemType Directory -Path $shotsDir -Force | Out-Null }

    Invoke-GradleAndroid -GradleArgs @(":wear:testDebugUnitTest", "-Ddocshots=true", "-Ddocshots.outDir=$shotsDir", "--tests", "*WearDocShotsTest", "--rerun-tasks", "--no-daemon")
    Write-Host "[OK] Generated Wear OS screenshots in $shotsDir" -ForegroundColor Green
}

function Build-Android {
    Write-Host "`n==> Testing & Building PoundControl Android Companion APK..." -ForegroundColor Cyan
    $androidDir = Join-Path $PSScriptRoot "mobile\android"
    Invoke-GradleAndroid -GradleArgs @(":protocol:testDebugUnitTest", ":app:testDebugUnitTest", ":wear:testDebugUnitTest", ":app:assembleDebug", ":wear:assembleDebug", "--no-daemon")

    $apkSrc = Join-Path $androidDir "app\build\outputs\apk\debug\app-debug.apk"
    if (-not (Test-Path $apkSrc)) {
        Write-Error "Expected APK not found at $apkSrc."
    }
    $wearApkSrc = Join-Path $androidDir "wear\build\outputs\apk\debug\wear-debug.apk"
    if (-not (Test-Path $wearApkSrc)) {
        Write-Error "Expected Wear APK not found at $wearApkSrc."
    }
    if (-not (Test-Path $BinDir)) { New-Item -ItemType Directory -Path $BinDir | Out-Null }
    $apkOut = Join-Path $BinDir "poundcontrol-android.apk"
    $wearApkOut = Join-Path $BinDir "poundcontrol-wear.apk"
    Copy-Item -Path $apkSrc -Destination $apkOut -Force
    Copy-Item -Path $wearApkSrc -Destination $wearApkOut -Force
    Write-Host "[OK] Successfully built $apkOut" -ForegroundColor Green
    Write-Host "[OK] Successfully built $wearApkOut" -ForegroundColor Green
}

switch ($Target) {
    "all"                { Run-Lint; Run-Tests; Build-GUI }
    "gui"                { Build-GUI }
    "installer"          { Build-Installer }
    "wasm"               { Build-Wasm }
    "android"            { Build-Android }
    "test"               { Run-Tests }
    "screenshots"        { Generate-Screenshots }
    "screenshots-mobile" { Generate-MobileScreenshots }
    "lint"               { Run-Lint }
    "clean"              { Clean-Artifacts }
}
