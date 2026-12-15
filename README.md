# LocalSignTools

LocalSignTools signs IPA files on your Mac using the web interface, headless CLI or a watched folder. All three use the same integrated builder. Developer account profiles use fastlane to contact Apple. A custom profile lets you supply an existing provisioning profile and skip Apple account login.

## Upstream versions

- [SignTools v3.1.0](https://github.com/SignTools/SignTools/tree/620226ef9b72bc054772f1184b8cf4b3c6883c72) supplies the web UI, storage, icon extraction and Go dependency versions.
- [SignTools-CI e22cd19](https://github.com/SignTools/SignTools-CI/tree/e22cd19667d2d800821d006c25ab8b77168cb9e1) supplies the signing script and universal insert_dylib. Local changes keep job files and results on disk and retain the fastlane retry logic.
- The integrated builder reports current queue counts at the app status URL. Signing logs stay in the terminal. No external builder service is required.

## Features

- **Integrated Builder**: Signing operations run internally (no separate server required)
- **Headless CLI Mode**: Complete command-line interface for signing operations without starting a web server
- **Watch Folder Mode**: Automatically sign IPA files when they are added to a watch folder
- **Easy Setup**: Automated setup script that checks dependencies and builds the project
- **Dependency Auto-Check**: Automatically checks for required dependencies on startup
- **Automatic npm Install**: npm dependencies are automatically installed when needed
- **Simple Configuration**: Only the integrated version is included, keeping the codebase clean
- **Automatic Port Management**: Automatically uses a random port if the default port is in use
- **Automatic Cleanup**: Automatically removes old upload files
- **2FA Support**: Supports Apple Developer Account two-factor authentication
- **Custom Provisioning Profiles**: Support for both developer account and custom provisioning profile modes
- **Web Interface**: Easy-to-use browser-based interface

## Requirements

- macOS (required for iOS app signing)
- Go 1.26.0 or higher (for building)
- fastlane (required for developer account profiles)
- Python 3.9 or later (signing scripts)
- Node.js and npm (the web build uses npm to run Bun 1.4.5 if needed)

### Installing Dependencies

```bash
# Install fastlane
brew install fastlane
# or
gem install fastlane

# Install missing build and runtime tools as needed
brew install go python node
```

## Setup

### Quick Start (Recommended)

Run the setup script from the project root:

```bash
cd LocalSignTools

# Run the setup script (checks dependencies, installs npm packages, and builds)
./setup.sh
```

The `setup.sh` script will:
1. Check for required dependencies (Go, fastlane, Python3, Node.js, npm)
2. Install npm dependencies automatically (`builder/node-utils/`)
3. Download Go dependencies
4. Build the embedded web UI and the `SignTools` executable

After building, [configure the project](#3-prepare-configuration-file) and [add a signing profile](#4-set-up-signing-profiles) before signing your first IPA.

### Manual Setup

If you prefer to set up manually or need more control, follow the steps below.

### 1. Build the Project

#### Option A: Automated Setup Script (Recommended)

```bash
cd LocalSignTools

# Run the setup script
./setup.sh
```

This will automatically check dependencies, install npm packages, and build the project.

#### Option B: Build .app Bundle (Recommended for Double-Click Launch)

```bash
cd LocalSignTools

# Download dependencies
go mod download

# Build .app bundle (includes building the executable)
./build_app.sh
```

This will create `SignTools.app` which can be double-clicked to launch.

**Note:** You only need to run `build_app.sh` when:
- You modify the source code (Go files in the project root or files in `src/`)
- You update dependencies (`go.mod`)
- You change the `.app` bundle structure or wrapper script

You do **NOT** need to rebuild when:
- Adding or modifying files in the `data/` folder (profiles, apps, uploads)
- Changing the `signer-cfg.yml` configuration file
- Modifying files in the `builder/` directory

Keep `SignTools.app` in the project root alongside `builder/`, `data/` and `signer-cfg.yml`. The launcher uses that directory at runtime. Restart the server after changing profiles or configuration.

#### Option C: Build Executable Only (Manual)

```bash
cd LocalSignTools

# Download dependencies
go mod download

# Build the embedded web UI, then compile the entire Go package
./scripts/build-web.sh
go build -o SignTools .
```

### 2. Dependency Checks

The application automatically checks for required dependencies on startup:
- **fastlane**: Used for developer account authentication and provisioning
- **Python 3**: Required for signing scripts
- **Node.js / npm**: Required for signing scripts
- **npm dependencies**: Automatically installed if missing (`builder/node-utils/node_modules`)

If dependencies are missing, the application will display warnings with instructions on how to install them. You can also run `./setup.sh` to automatically set up everything.

**Note:** npm dependencies in `builder/node-utils/` are automatically installed when needed during signing operations, so you don't need to manually run `npm install` in most cases.

### 3. Prepare Configuration File

Run `./SignTools -host 127.0.0.1` from the project root to generate `signer-cfg.yml` on first launch. Stop the server with Ctrl+C before editing the file. Keep the generated `builder_key` when changing these settings.

```yaml
builder:
    integrated:
        enable: true
        sign_files_dir: ./builder
        entrypoint: sign.py
        job_timeout_mins: 15
server_url: http://localhost:8080
save_dir: data
cleanup_interval_mins: 5
sign_timeout_mins: 60
```

### 4. Set Up Signing Profiles

Create one complete directory per profile under `data/profiles/` (or `<save_dir>/profiles/`). Pass the directory name to `-profile`. The web interface displays the label in `name.txt`.

Both the server and CLI validate all profile directories at startup. An empty or incomplete directory can prevent startup even when another profile is selected. Prepare new profiles outside this directory and move them in when complete.

#### Developer Account Profile

Place the following files in `data/profiles/developer_account/`:

- `cert.p12`: Signing certificate and matching private key
- `cert_pass.txt`: Certificate password
- `account_name.txt`: Apple Developer Account email address
- `account_pass.txt`: Apple Developer Account password
- `name.txt`: Display name (e.g., "Development")

#### Custom Provisioning Profile

Place the following files in `data/profiles/custom_profile/`:

- `cert.p12`: Signing certificate and matching private key
- `cert_pass.txt`: Certificate password
- `prov.mobileprovision`: Provisioning profile (required for custom profiles)
- `name.txt`: Profile name

The signer embeds the supplied profile directly and keeps the original bundle ID by default. Choose a profile that covers the signing certificate and the target bundle ID. Use `-args "-n"` to select the profile’s application ID. For a wildcard ID of `*`, the signer keeps the original bundle ID.

Keep both account files out of this directory. The presence of `account_name.txt` selects developer account mode and makes `account_pass.txt` mandatory.

### 5. Set Permissions for Sensitive Files

Restrict permissions on files containing sensitive information:

```bash
find data/profiles -type f -exec chmod 600 {} +
chmod 600 signer-cfg.yml
```

## Usage

### Method 1: Headless CLI Mode (Command Line)

Run the following commands from the project root. Create the output directory first and choose a separate output path. An existing output file will be overwritten.

```bash
./SignTools -headless \
  -ipa /path/to/app.ipa \
  -profile developer_account \
  -output /path/to/signed.ipa \
  -args "-a -d" \
  -bundle-id com.example.app
```

**CLI Mode Flags:**
- `-headless`: Enable CLI mode (required)
- `-ipa <path>`: Path to the IPA file to sign (required)
- `-profile <name>`: Profile name from `data/profiles/` (required)
- `-output <path>`: Output path for signed IPA (required)
- `-args "<args>"`: Optional signing arguments (e.g., `-a -d -m`)
  See [Signing arguments](#signing-arguments) for the complete list.
- `-bundle-id <id>`: Optional custom bundle ID
- `-builder <id>`: Optional builder ID (defaults to "Integrated")

**Example:**
```bash
# Basic signing
./SignTools -headless -ipa MyApp.ipa -profile developer_account -output MyApp-signed.ipa

# With signing arguments
./SignTools -headless -ipa MyApp.ipa -profile developer_account -output MyApp-signed.ipa -args "-a -d"

# With custom bundle ID
./SignTools -headless -ipa MyApp.ipa -profile developer_account -output MyApp-signed.ipa -bundle-id com.custom.bundle

# Using custom provisioning profile
./SignTools -headless -ipa MyApp.ipa -profile custom_profile -output MyApp-signed.ipa
```

For account profiles, keep the terminal available in case Apple requires verification.

#### Signing Arguments

The `-args` flag accepts the following signing arguments:

- `-a`: Adjust device family support in Info.plist. This does not register devices or change the provisioning profile.
- `-d`: Enable debugging with a development certificate
- `-m`: Adjust full-screen and orientation settings for Mac compatibility
- `-s`: Enable file sharing
- `-e`: Encode bundle ID
- `-p`: Patch bundle ID
- `-o`: Force original bundle ID
- `-n`: Use the supplied provisioning profile’s application ID, overriding `-bundle-id`

Multiple arguments can be combined: `-args "-a -d -m"`

#### 2FA in CLI Mode

CLI and Watch Folder use standard input. If Apple sends a code, enter the six digits and press Return within the 60-second authentication window. Terminal input is hidden. No web server is required. A cached session can finish without a code.

For unattended signing, use a valid session or a custom provisioning profile. When a new code is required and standard input is closed, authentication can fail. The watcher reports the failure and follows the configured failed-folder behavior.

#### Exit Codes

- `0`: Signing completed successfully
- Non-zero: Signing failed (check error messages)

### Method 2: Using .app Bundle (Recommended for Double-Click Launch)

1. Build the .app bundle:
```bash
./build_app.sh
```

2. Double-click `SignTools.app` in Finder, or run:
```bash
open SignTools.app
```

The application will launch in a Terminal window. The web interface will be available at `http://localhost:8080` (or a random port if 8080 is in use).

#### Running CLI Mode from .app Bundle

You can also run CLI mode directly from the `.app` bundle:

```bash
# Method 1: Using the wrapper script (recommended)
SignTools.app/Contents/MacOS/SignTools \
  -headless \
  -ipa /path/to/app.ipa \
  -profile developer_account \
  -output /path/to/signed.ipa \
  -args "-a -d"

# Method 2: Using the binary directly
SignTools.app/Contents/MacOS/SignTools.bin \
  -headless \
  -ipa /path/to/app.ipa \
  -profile developer_account \
  -output /path/to/signed.ipa
```

**Note:** When using CLI mode from the `.app` bundle, the wrapper script will detect the `-headless` flag and run the command directly in your current terminal (without opening a new Terminal window). For server mode (without `-headless`), a new Terminal window will be opened.

### Method 3: Web Server Mode (Traditional)

Start the web server and use the browser interface:

```bash
./SignTools -host 127.0.0.1
# Or choose another port
./SignTools -host 127.0.0.1 -port 8081
```

The default listen host is empty (all interfaces). Use `-host 127.0.0.1` for access from this Mac only. The `server_url` setting controls generated links.

#### Access Web Interface

Open the following URL in your browser:

```
http://localhost:8080
```

If port 8080 is in use, a random port will be automatically assigned. Check the startup logs to see the actual port number.

### Method 4: Watch Folder Mode (Automated Signing)

Automatically sign IPA files when they are added to a watch folder using the `watch_folder.py` script:

```bash
# Move completed inputs out of the watch folder
python3 watch_folder.py \
  -w ~/Desktop/WatchFolder \
  -o ~/Desktop/Signed \
  -p developer_account \
  --processed-folder ~/Desktop/Processed \
  --failed-folder ~/Desktop/Failed

# With signing arguments
python3 watch_folder.py \
  -w ~/Desktop/WatchFolder \
  -o ~/Desktop/Signed \
  -p developer_account \
  -a "-a -d" \
  --processed-folder ~/Desktop/Processed \
  --failed-folder ~/Desktop/Failed \
  -l ~/Desktop/watch.log
```

**Watch Folder Options:**
- `-w, --watch-folder`: Folder to watch for IPA files (required)
- `-o, --output-folder`: Folder to save signed IPA files (required)
- `-p, --profile`: Profile name from `data/profiles/` (required)
- `-a, --args`: Signing arguments (e.g., `-a -d -m`)
- `-b, --bundle-id`: Custom bundle ID (optional)
- `--processed-folder`: Folder to move processed IPA files (optional, originals remain in place if omitted)
- `--failed-folder`: Folder to move failed IPA files (optional)
- `-l, --log-file`: Log file path (optional)
- `-i, --poll-interval`: Polling interval in seconds (default: 2.0). Set this on the command line because the current parser default takes precedence over the JSON value.
- `-c, --config`: Configuration file (JSON format)
- `--sign-tools-path`: Path to SignTools executable (optional, auto-detected if not specified)

**SignTools Path Detection:**

The script automatically searches for the SignTools executable in the following order:
1. Explicitly specified path (from `--sign-tools-path` argument or config file)
2. `SIGNTOOLS_PATH` environment variable
3. Script directory (same directory as `watch_folder.py`)
4. Parent directory (project root)
5. Project root (detected by presence of `signer-cfg.yml` or `go.mod`)
6. `PATH` environment variable
7. Current working directory

If SignTools is not found, the script will display a detailed error message with instructions on how to specify the path.

**Using Configuration File:**

Create a configuration file `watch_config.json`:

```json
{
  "watch_folder": "~/Desktop/WatchFolder",
  "output_folder": "~/Desktop/Signed",
  "profile": "developer_account",
  "sign_args": "-a -d",
  "bundle_id": null,
  "processed_folder": "~/Desktop/Processed",
  "failed_folder": "~/Desktop/Failed",
  "log_file": "~/Desktop/watch_folder.log",
  "poll_interval": 2.0,
  "sign_tools_path": null
}
```

Then run:

```bash
python3 watch_folder.py -c watch_config.json
```

**Watch folder behavior**

The watcher checks the file size twice, 0.5 seconds apart. For large transfers, move the finished IPA into the watch folder after copying completes. The watcher saves `MyApp.ipa` as `MyApp_signed.ipa` in the output folder.

Use separate directories for input, output, processed files and failures. When a destination is omitted, the original stays in the watch folder and can be picked up again on the next scan. This can repeat signing or trigger another login attempt.

**To stop the watch folder script, press Ctrl+C.**

## Two-Factor Authentication (2FA)

Apple may request a six-digit code during developer account login. The 60-second window starts when fastlane begins authentication. A cached session may complete without a code.

- **Web** — Wait for **Processing**, then open the key button on the app card. Submit the code once. After a restart or retry, reopen the form from the current card. A stale form or a second submission returns HTTP 409.
- **CLI and watch folder** — Enter the code in the terminal and press Return. Terminal echo is disabled during authentication. See [2FA in CLI mode](#2fa-in-cli-mode) for unattended runs.

If Apple rejects the code, start another signing attempt. A successful form submission means the current job accepted the code. Check the signing result separately.

### Troubleshooting 2FA

If you're not receiving 2FA codes, use the included debugging scripts:

```bash
# Check 2FA configuration and system status
./check_2fa.sh

# Test fastlane authentication directly (interactive)
./debug_2fa.sh
```

Both scripts target `data/profiles/developer_account/`. They do not follow the profile selected in the web interface or CLI.

- `check_2fa.sh` prints the account email and checks fixed ports. Its port 8090 and builder log checks refer to the former standalone builder. For the integrated builder, use the server startup URL and terminal output.
- `debug_2fa.sh` attempts a **real fastlane login**. Apple may ask for a code. This checks authentication only.

Things to check:
- Is the email address in `account_name.txt` correct?
- Is 2FA enabled on your Apple Developer Account?
- Is your account locked?
- Are you receiving 2FA codes within 60 seconds?

## File Management

### Automatic Cleanup

The web server checks for expired uploads and jobs at startup and every `cleanup_interval_mins` (default 5 minutes). The age threshold is `sign_timeout_mins` (default 60 minutes). Saved apps and profiles are outside this cleanup.

### Manual Cleanup

```bash
# Delete old files in uploads directory
find data/uploads -type f -mtime +1 -delete
```

## Troubleshooting

### Port Already in Use

If the default port (8080) is in use, a random port will be automatically assigned. Check the startup logs to see the actual port number.

### Signing Fails

1. Verify that fastlane is correctly installed
2. Check that certificates and profiles are correctly configured
3. Check the logs (use `-log-level 0` for detailed logs)

```bash
./SignTools -log-level 0
```

**Improved Error Messages:**
- App ID registration errors now show clear messages with suggested solutions
- If an App ID already exists, the process continues automatically
- App ID creation failures include detailed error information
- Provisioning profile errors provide specific guidance

**Common Issues:**
- **App ID not found**: The system will attempt to create it automatically. If creation fails, check your Apple Developer account permissions.
- **Provisioning profile not found**: For custom profiles, ensure `prov.mobileprovision` exists in the profile directory.
- **Certificate issues**: Verify that `cert.p12` and `cert_pass.txt` are correct and accessible.

### 2FA Codes Not Received

1. Verify the email address in `account_name.txt`
2. Test fastlane authentication with `debug_2fa.sh`
3. Check your Apple Developer Account settings

## Directory Structure

```
LocalSignTools/
├── SignTools                 # Main executable (built)
├── SignTools.app            # macOS .app bundle (built)
├── main.go                  # Startup, flags and dependency checks
├── server.go                # Routes, authentication and upload endpoints
├── apps.go                  # App downloads, install pages and manifests
├── signing.go               # HTTP signing requests and 2FA
├── index.go                 # Dashboard and live updates
├── tweaks.go                # Tweak library
├── tests/                   # Offline Python tests
├── setup.sh                 # Automated setup script (checks dependencies, installs npm packages, builds)
├── build_app.sh             # Script to build .app bundle
├── watch_folder.py          # Watch folder script for automated signing
├── watch_config.example.json # Example configuration for watch folder
├── debug_2fa.sh             # 2FA debugging script
├── check_2fa.sh             # 2FA troubleshooting script
├── signer-cfg.yml           # Configuration file
├── data/                    # Data directory
│   ├── apps/               # Uploaded applications
│   ├── profiles/           # Signing profiles
│   │   └── developer_account/  # Example profile
│   └── uploads/            # Temporary upload files
├── builder/                # Signing scripts
│   ├── sign.py             # Main signing script
│   ├── node-utils/         # Node.js utilities
│   └── lib*/               # Library files
└── src/                     # Source code
    ├── assets/             # Web assets and templates
    ├── builders/           # Builder implementations
    ├── config/             # Configuration management
    ├── server/             # Server utilities
    ├── signing/            # Shared web and CLI signing workflow
    ├── storage/            # Storage, job queue and signing inputs
    ├── tunnel/             # Tunnel providers (ngrok, cloudflare)
    ├── web/                # TypeScript sources
    └── util/               # Utility functions
```

## Configuration Details

### Main Settings

- `cleanup_interval_mins`: Cleanup execution interval (minutes)
- `sign_timeout_mins`: Age threshold for upload and job cleanup (minutes)
- `server_url`: Server URL
- `save_dir`: Data storage directory

### Builder Settings

These keys are nested under `builder` in `signer-cfg.yml`.

- `integrated.enable`: Keep enabled. Startup requires at least one builder.
- `integrated.sign_files_dir`: Directory containing signing scripts
- `integrated.entrypoint`: Entry point script
- `integrated.job_timeout_mins`: Time limit for an integrated signing job (default 15 minutes), separate from the 60-second authentication window

## Security

- Keep `signer-cfg.yml` private. It contains the generated builder key. Restrict it and profile files to mode `600`.
- Designed for local environment use
- Basic authentication protects the dashboard and management actions. Some install and download URLs remain accessible without a login.

```yaml
basic_auth:
    enable: true
    username: admin
    password: YOUR_PASSWORD
```

## Differences from Original SignTools

LocalSignTools is a simplified version of SignTools with the following features removed:

- GitHub Actions Builder
- Semaphore CI Builder
- Self-hosted Builder (external server)

Only the integrated builder is supported, optimized for local environment use.

## License

This project is licensed under the **GNU Affero General Public License v3.0 (AGPL-3.0)**.

See the `LICENSE` file for the full license text.

### License Summary

- ✅ **Commercial use**: Allowed
- ✅ **Modification**: Allowed
- ✅ **Distribution**: Allowed
- ✅ **Private use**: Allowed
- ✅ **Patent use**: Allowed
- ❌ **Sublicensing**: Not allowed
- ❌ **Liability**: No warranty provided
- ⚠️ **Copyleft**: Modifications must be released under the same license
- ⚠️ **Network use**: If you modify and run on a server, you must provide source code to users

This project is based on [SignTools](https://github.com/SignTools/SignTools), which is also licensed under AGPL-3.0.

## Special Thanks

This project is based on [SignTools](https://github.com/SignTools/SignTools), an open-source iOS app signing tool. LocalSignTools is a simplified local-only version that maintains compatibility with the original project's signing infrastructure while focusing on ease of use for local development.

We would like to express our gratitude to the original SignTools project and its contributors for creating an excellent foundation for iOS app signing workflows.

## Regression checks

Run from the project root on macOS. The first build may download dependencies. Build the embedded UI before running Go tests or compiling the package with `go build .`.

```bash
./scripts/build-web.sh
go vet ./...
go test -race -count=1 ./...
python3 -m unittest discover -s tests -v
```

The Go tests cover web routes, live updates, signing inputs and 2FA job cleanup. The Python tests build a temporary binary and exercise CLI, web and watch folder flows, including rejected codes, cancellation and provisioning retries.

These tests use temporary data and stand-ins for fastlane, security and codesign. They do not log in to Apple, modify the login keychain or verify an actual device installation.

## Contributing

This is a local-only version focused on simplicity. For contributions to the main SignTools project, please refer to the [original repository](https://github.com/SignTools/SignTools).
