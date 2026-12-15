// LocalSignTools - A simplified local-only version of SignTools
//
// Copyright (C) 2024 LocalSignTools Contributors
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published
// by the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.
//
// ---
//
// This project is based on SignTools (https://github.com/SignTools/SignTools)
// Copyright (C) SignTools Contributors
//
// SignTools is licensed under the GNU Affero General Public License v3.0.
// This derivative work maintains the same license and includes modifications
// to create a local-only version with integrated builder support.

package main

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"LocalSignTools/src/config"
	"LocalSignTools/src/signing"
	"LocalSignTools/src/storage"
	"LocalSignTools/src/tunnel"
)

func main() {
	host := flag.String("host", "", "Listen host, empty for all")
	port := flag.Uint64("port", 8080, "Listen port")
	configFile := flag.String("config", "signer-cfg.yml", "Configuration file")
	ngrokHost := flag.String("ngrok-host", "", "Ngrok web interface host. "+
		"Used to automatically parse the server_url")
	cloudflaredHost := flag.String("cloudflared-host", "", "cloudflared metrics host. "+
		"Used to automatically parse the server_url")
	logJson := flag.Bool("log-json", false, "If enabled, outputs logs in JSON instead of pretty printing them.")
	logLevel := flag.Uint("log-level", uint(zerolog.InfoLevel), "Logging level, 0 (debug) - 5 (panic).")

	// CLI mode flags
	headless := flag.Bool("headless", false, "Run in headless CLI mode (no web server)")
	ipaPath := flag.String("ipa", "", "IPA file path (required for headless mode)")
	profileName := flag.String("profile", "", "Profile name from data/profiles/ (required for headless mode)")
	outputPath := flag.String("output", "", "Output path for signed IPA (required for headless mode)")
	signArgs := flag.String("args", "", "Signing arguments (optional, e.g., '-a -d')")
	userBundleID := flag.String("bundle-id", "", "Custom bundle ID (optional)")
	builderID := flag.String("builder", "", "Builder ID (optional, defaults to 'Integrated')")

	flag.Parse()

	zerolog.SetGlobalLevel(zerolog.Level(*logLevel))
	if !*logJson {
		log.Logger = log.Output(zerolog.ConsoleWriter{Out: os.Stderr})
	}

	// Check dependencies before loading config
	checkDependencies()

	config.Load(*configFile)
	storage.Load()

	switch {
	case *ngrokHost != "":
		config.Current.ServerUrl = getPublicUrlFatal(&tunnel.Ngrok{Host: *ngrokHost, Proto: "https"})
	case *cloudflaredHost != "":
		config.Current.ServerUrl = getPublicUrlFatal(&tunnel.Cloudflare{Host: *cloudflaredHost})
	}

	if *headless {
		// CLI mode
		if *ipaPath == "" || *profileName == "" || *outputPath == "" {
			log.Fatal().Msg("headless mode requires -ipa, -profile, and -output flags")
		}

		opts := signing.CLISigningOptions{
			IPAFile:      *ipaPath,
			ProfileName:  *profileName,
			OutputPath:   *outputPath,
			SignArgs:     *signArgs,
			UserBundleID: *userBundleID,
			BuilderID:    *builderID,
		}

		if err := signing.RunCLISigning(opts); err != nil {
			log.Fatal().Err(err).Msg("CLI signing failed")
		}

		return
	}

	serve(*host, *port)
}

// checkDependencies checks for required external dependencies and logs warnings for missing ones
func checkDependencies() {
	var missing []string
	var warnings []string

	// Check fastlane
	if _, err := exec.LookPath("fastlane"); err != nil {
		missing = append(missing, "fastlane")
		log.Warn().Msg("fastlane not found. Install with: brew install fastlane or gem install fastlane")
	}

	// Check Python3
	if _, err := exec.LookPath("python3"); err != nil {
		missing = append(missing, "python3")
		log.Warn().Msg("python3 not found. Python 3 is typically included with macOS. Please install manually if needed.")
	}

	// Check Node.js
	if _, err := exec.LookPath("node"); err != nil {
		missing = append(missing, "node")
		log.Warn().Msg("Node.js not found. Install with: brew install node")
	} else {
		// Check npm (usually comes with Node.js)
		if _, err := exec.LookPath("npm"); err != nil {
			warnings = append(warnings, "npm")
			log.Warn().Msg("npm not found. npm usually comes with Node.js. Please ensure Node.js is properly installed.")
		}
	}

	// Check npm dependencies
	nodeUtilsDir := "builder/node-utils"
	nodeModulesDir := filepath.Join(nodeUtilsDir, "node_modules")
	if _, err := os.Stat(nodeModulesDir); os.IsNotExist(err) {
		warnings = append(warnings, "npm dependencies")
		log.Warn().Str("dir", nodeUtilsDir).Msg("npm dependencies not installed. They will be installed automatically when signing, or run: npm install --prefix builder/node-utils")
	}

	// Log summary
	if len(missing) > 0 {
		log.Warn().Strs("missing", missing).Msg("some required dependencies are missing. The application may not work correctly.")
		log.Info().Msg("To install missing dependencies, run: ./setup.sh")
	}

	if len(warnings) > 0 && len(missing) == 0 {
		// Only show warnings if no critical dependencies are missing
		log.Info().Strs("warnings", warnings).Msg("some optional dependencies are missing, but they will be handled automatically if needed")
	}
}

// getPublicUrlFatal obtains a public URL from a tunnel provider, or exits on error
func getPublicUrlFatal(provider tunnel.Provider) string {
	log.Info().Msg("obtaining server url")
	serverUrl, err := tunnel.GetPublicUrl(provider, 15*time.Second)
	if err != nil {
		log.Fatal().Err(err).Send()
	}
	return serverUrl
}
