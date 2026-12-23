package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/MobAI-App/ios-builder/internal/build"
	"github.com/spf13/cobra"
)

var macosCmd = &cobra.Command{
	Use:   "macos",
	Short: "Native macOS application commands",
}

var macosBuildCmd = &cobra.Command{
	Use:   "build",
	Short: "Build a native macOS application through the central builder",
	Long: `Snapshots the working tree and builds it on the central macOS runner by
running macos.buildScript from builder.json (with bash, from the repository
root). The single file the script leaves at macos.artifact is returned
encrypted and saved, decrypted, under its own name in the output directory.

The build is unsigned by the central builder: whatever signing the script does
itself (for example an ad hoc signature) is all the application carries.`,
	RunE: runMacOSBuild,
}

func init() {
	macosBuildCmd.Flags().StringP("output", "o", "dist", "Output directory for the artifact and log")
	macosBuildCmd.Flags().Duration("timeout", 45*time.Minute, "Build timeout")
	macosBuildCmd.Flags().Duration("mac-wait", build.DefaultMacWait, "How long to keep asking for a free Mac; does not use up --timeout")
	macosBuildCmd.Flags().StringP("remote", "r", "origin", "Git remote to push the working-tree snapshot to")
	macosCmd.AddCommand(macosBuildCmd)
	rootCmd.AddCommand(macosCmd)
}

func runMacOSBuild(cmd *cobra.Command, _ []string) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	if !cfg.IsCentral() {
		return fmt.Errorf("`builder macos build` requires backend=central")
	}
	if !cfg.IsMacOS() {
		return fmt.Errorf("builder.json needs macos.buildScript and macos.artifact")
	}
	outputDir, _ := cmd.Flags().GetString("output")
	timeout, _ := cmd.Flags().GetDuration("timeout")
	macWait, _ := cmd.Flags().GetDuration("mac-wait")
	remote, _ := cmd.Flags().GetString("remote")
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runBuild(ctx, cfg, build.BuildOptions{OutputDir: outputDir, Timeout: timeout, MacWait: macWait, MacOS: true, Remote: remote})
}
