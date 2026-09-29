// Package panel assembles the control plane and owns its command and service lifecycles.
package panel

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/version"
)

const (
	productName               = "Virtoka"
	shutdownTimeout           = 15 * time.Second
	maximumSecretFile         = 16 << 10
	maximumHTTPBody           = 512 << 10
	quickCommandTimeout       = 2 * time.Minute
	maintenanceCommandTimeout = 2 * time.Hour
	backupCommandTimeout      = 6 * time.Hour
	restoreCommandTimeout     = 12 * time.Hour
)

type command string

const (
	commandServe           command = "serve"
	commandCheck           command = "check"
	commandInit            command = "init"
	commandInitialAdmin    command = "create-initial-admin"
	commandBackup          command = "backup"
	commandRestore         command = "restore"
	commandVerifyRelease   command = "verify-release"
	commandUpdateStatus    command = "update-status"
	commandUninstallCheck  command = "uninstall-check"
	commandDatabaseMigrate command = "database-migrate"
	commandDatabaseCheck   command = "database-check"
	commandUpdateExecute   command = "update-execute"
)

type options struct {
	command           command
	configPath        string
	email             string
	lastName          string
	firstName         string
	outputPath        string
	recipient         string
	backupRemote      string
	rcloneConfig      string
	retryUpload       bool
	archive           string
	identity          string
	replace           bool
	bundlePath        string
	updateID          string
	version           bool
	backup            string
	adminUser         string
	adminPasswordFile string
}

// Run executes a Panel command and returns its process exit status.
func Run(root context.Context, arguments []string, stdin io.Reader, stdout, stderr io.Writer) int {
	options, err := parseOptions(arguments, stderr)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if options.version {
		fmt.Fprintln(stdout, version.String())
		return 0
	}
	ctx, cancel := commandContext(root, options.command)
	defer cancel()
	switch options.command {
	case commandServe:
		err = serve(ctx, options, stderr)
	case commandCheck:
		err = check(ctx, options, stdout)
	case commandInit:
		err = initialize(ctx, options, stdout)
	case commandInitialAdmin:
		err = initializeAdministrator(ctx, options, stdin, stdout)
	case commandBackup:
		err = backupControlPlane(ctx, options, stdout)
	case commandRestore:
		err = restoreControlPlane(ctx, options, stdout)
	case commandVerifyRelease:
		err = verifyRelease(ctx, options, stdout)
	case commandUpdateStatus:
		err = releaseUpdateStatus(ctx, options, stdout)
	case commandUninstallCheck:
		err = uninstallCheck(ctx, options, stdout)
	case commandDatabaseMigrate:
		err = migrateDatabase(ctx, options, stdout)
	case commandDatabaseCheck:
		err = checkDatabase(ctx, options, stdout)
	case commandUpdateExecute:
		err = executePanelUpdate(ctx, options)
	default:
		err = fmt.Errorf("unknown command")
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func commandContext(root context.Context, selected command) (context.Context, context.CancelFunc) {
	switch selected {
	case commandServe:
		return context.WithCancel(root)
	case commandBackup:
		return context.WithTimeout(root, backupCommandTimeout)
	case commandRestore:
		return context.WithTimeout(root, restoreCommandTimeout)
	case commandInit, commandDatabaseMigrate, commandUpdateExecute:
		return context.WithTimeout(root, maintenanceCommandTimeout)
	default:
		return context.WithTimeout(root, quickCommandTimeout)
	}
}

func parseOptions(arguments []string, output io.Writer) (options, error) {
	if len(arguments) == 1 && (arguments[0] == "--version" || arguments[0] == "-v") {
		return options{command: commandServe, version: true}, nil
	}
	selected := commandServe
	if len(arguments) >= 2 && arguments[0] == "database" {
		switch arguments[1] {
		case "migrate":
			selected = commandDatabaseMigrate
		case "check":
			selected = commandDatabaseCheck
		default:
			return options{}, fmt.Errorf("unknown database command %q", arguments[1])
		}
		arguments = arguments[2:]
	} else if len(arguments) >= 2 && arguments[0] == "update" {
		switch arguments[1] {
		case "execute":
			selected = commandUpdateExecute
		default:
			return options{}, fmt.Errorf("unknown update command %q", arguments[1])
		}
		arguments = arguments[2:]
	} else if len(arguments) != 0 && !strings.HasPrefix(arguments[0], "-") {
		selected = command(arguments[0])
		arguments = arguments[1:]
	}
	if selected != commandServe && selected != commandCheck && selected != commandInit && selected != commandInitialAdmin &&
		selected != commandBackup && selected != commandRestore &&
		selected != commandVerifyRelease && selected != commandUpdateStatus &&
		selected != commandUninstallCheck && selected != commandDatabaseMigrate &&
		selected != commandDatabaseCheck && selected != commandUpdateExecute {
		return options{}, fmt.Errorf("unknown command %q", selected)
	}
	flags := flag.NewFlagSet("virtoka "+string(selected), flag.ContinueOnError)
	flags.SetOutput(output)
	parsed := options{command: selected, email: "admin@admin.admin", lastName: "admin", firstName: "admin",
		adminUser: "virtoka_admin", adminPasswordFile: "/etc/virtoka/database-admin.password"}
	flags.StringVar(&parsed.configPath, "config", "", "main TOML configuration file")
	if selected == commandInit || selected == commandDatabaseMigrate {
		flags.StringVar(&parsed.adminUser, "database-admin-user", parsed.adminUser, "PostgreSQL migration owner")
		flags.StringVar(&parsed.adminPasswordFile, "database-admin-password-file", parsed.adminPasswordFile, "root-only PostgreSQL migration owner password file")
	}
	if selected == commandInitialAdmin {
		flags.StringVar(&parsed.email, "email", parsed.email, "initial administrator email")
		flags.StringVar(&parsed.lastName, "last-name", parsed.lastName, "initial administrator last name")
		flags.StringVar(&parsed.firstName, "first-name", parsed.firstName, "initial administrator first name")
	}
	if selected == commandBackup {
		flags.StringVar(&parsed.outputPath, "output", "", "new absolute .age backup path")
		flags.StringVar(&parsed.recipient, "recipient", "", "external age X25519 recipient")
		flags.StringVar(&parsed.backupRemote, "remote", "", "remote backup directory in rclone remote:path format; excludes --output")
		flags.StringVar(&parsed.rcloneConfig, "rclone-config", "", "absolute rclone configuration path for remote backup")
		flags.BoolVar(&parsed.retryUpload, "retry-upload", false, "retry a failed remote upload once")
	}
	if selected == commandRestore {
		flags.StringVar(&parsed.archive, "archive", "", "absolute encrypted backup path")
		flags.StringVar(&parsed.identity, "identity", "", "absolute external age X25519 identity file")
		flags.BoolVar(&parsed.replace, "replace", false, "replace an existing stopped Panel state")
		flags.StringVar(&parsed.adminUser, "database-admin-user", parsed.adminUser, "PostgreSQL restore administrator")
		flags.StringVar(&parsed.adminPasswordFile, "database-admin-password-file", parsed.adminPasswordFile, "root-only PostgreSQL administrator password file")
	}
	if selected == commandVerifyRelease {
		flags.StringVar(&parsed.bundlePath, "bundle", "", "verified candidate bundle staged below the fixed update root")
	}
	if selected == commandUpdateStatus {
		flags.StringVar(&parsed.updateID, "update-id", "", "durable release update identity")
	}
	if selected == commandUninstallCheck {
		flags.StringVar(&parsed.backup, "backup", "", "optional matching encrypted backup archive")
	}
	if err := flags.Parse(arguments); err != nil {
		return options{}, err
	}
	if flags.NArg() != 0 {
		return options{}, fmt.Errorf("unexpected positional arguments")
	}
	return parsed, nil
}
