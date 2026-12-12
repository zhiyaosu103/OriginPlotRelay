package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	bridgeassets "origin-mcp/bridge_py"
)

const startApp = "Origin MCP v2 Bridge Start"
const stopApp = "Origin MCP v2 Bridge Stop"
const appOwnershipFile = "origin-mcp-install.txt"
const stopExecutable = "origin-mcp.exe"

var appSuffixPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,23}$`)
var bridgeRuntimeFiles = []string{"start.py", "server.py", "operations.py", "l2.py", "excel.py", "native_origin.py", "native_origin.c"}

const stopScript = `Set files = CreateObject("Scripting.FileSystemObject")
Set shell = CreateObject("WScript.Shell")
exe = files.BuildPath(files.GetParentFolderName(WScript.ScriptFullName), "origin-mcp.exe")
shell.Run Chr(34) & exe & Chr(34) & " stop", 0, True
`

func installOriginApp(args []string, output, diagnostics io.Writer) error {
	if runtime.GOOS != "windows" {
		return errors.New("the Origin App installer requires Windows")
	}
	flags := flag.NewFlagSet("install-origin-app", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	root := flags.String("app-root", "", "Origin Apps directory (defaults to the current user's Apps directory)")
	upstream := flags.String("upstream", "", "optional override directory for the bundled upstream icons and notices")
	origin := flags.String("origin-exe", "", "register the Apps now using the installed Origin64.exe")
	suffix := flags.String("app-suffix", "", "optional name suffix for a parallel App installation")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional argument")
	}
	names, err := appNames(*suffix)
	if err != nil {
		return err
	}
	if *origin != "" {
		if *root != "" {
			return errors.New("--app-root applies to staging only; Origin registers into the current Windows user's Apps directory")
		}
		return manageRegisteredApps(*origin, *upstream, names, false, output)
	}
	if *root == "" {
		base := os.Getenv("LOCALAPPDATA")
		if base == "" {
			return errors.New("LOCALAPPDATA is unset")
		}
		*root = filepath.Join(base, "OriginLab", "Apps")
	}
	appRoot, err := filepath.Abs(*root)
	if err != nil {
		return err
	}
	if strings.ContainsAny(appRoot, "\"\r\n%") {
		return errors.New("the Apps path cannot be represented in a LabTalk command")
	}
	if err := os.MkdirAll(appRoot, 0755); err != nil {
		return err
	}
	for _, name := range names {
		if _, err := os.Lstat(filepath.Join(appRoot, name)); !errors.Is(err, fs.ErrNotExist) {
			if err != nil {
				return err
			}
			return fmt.Errorf("existing App folder %q", filepath.Join(appRoot, name))
		}
	}
	stage, err := os.MkdirTemp(appRoot, ".origin-mcp-v2-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := stageOriginApps(stage, *upstream, names); err != nil {
		return err
	}
	if err := copyInstaller(filepath.Join(stage, names[1])); err != nil {
		return err
	}
	start, stop := filepath.Join(appRoot, names[0]), filepath.Join(appRoot, names[1])
	if err := os.Rename(filepath.Join(stage, names[0]), start); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(stage, names[1]), stop); err != nil {
		return errors.Join(err, os.Rename(start, filepath.Join(stage, names[0])))
	}
	fmt.Fprintf(output, "App files installed under %s\n", appRoot)
	fmt.Fprintln(output, "In Origin's Command Window, pack and then install both OPX files:")
	for _, name := range names {
		fmt.Fprintf(output, "mkOPX app:=\"%s\" opx:=\"%s\";\n", name, filepath.Join(appRoot, name+".opx"))
	}
	return nil
}

func appNames(suffix string) ([2]string, error) {
	names := [2]string{startApp, stopApp}
	if suffix == "" {
		return names, nil
	}
	if !appSuffixPattern.MatchString(suffix) {
		return names, errors.New("app suffix must be 1–24 letters, digits or hyphens, starting with a letter or digit")
	}
	for i := range names {
		names[i] += " " + suffix
	}
	return names, nil
}

func uninstallOriginApp(args []string, output, diagnostics io.Writer) error {
	flags := flag.NewFlagSet("uninstall-origin-app", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	origin := flags.String("origin-exe", "", "path to the installed Origin64.exe")
	suffix := flags.String("app-suffix", "", "suffix used at registration")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *origin == "" || flags.NArg() != 0 {
		return errors.New("uninstall-origin-app requires --origin-exe")
	}
	names, err := appNames(*suffix)
	if err != nil {
		return err
	}
	return manageRegisteredApps(*origin, "", names, true, output)
}

func stageOriginApps(stage, upstream string, names [2]string) error {
	start, stop := filepath.Join(stage, names[0]), filepath.Join(stage, names[1])
	for _, entry := range []struct{ dir, name, launcher, icon string }{
		{start, names[0], fmt.Sprintf(`run -pyf "%%@A%s\start.py";`, names[0]), "origin-mcp-start-icon.png"},
		{stop, names[1], fmt.Sprintf(`run -e wscript.exe "%%@A%s\stop.vbs";`, names[1]), "origin-mcp-stop-icon.png"},
	} {
		if err := os.Mkdir(entry.dir, 0755); err != nil {
			return err
		}
		manifest := fmt.Sprintf("[Package]\nID=0\nType=1\nName=%s\nVersion=10.1.0\nCategory=Import and Export\n\n[Origin]\nVersion=10.4\nPro=1\n\n[App]\nIcon=AppIcon.png\nLaunchScript=launch.ogs\n\n[AppEnable]\nAlways=1\n\n[Files]\nEncryptC=0\nLZ4=0\n", entry.name)
		if err := os.WriteFile(filepath.Join(entry.dir, "package.ini"), []byte(manifest), 0644); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(entry.dir, "launch.ogs"), []byte("[Main]\n"+entry.launcher+"\n"), 0644); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(entry.dir, appOwnershipFile), []byte(entry.name+"\n"), 0644); err != nil {
			return err
		}
		if err := writeAppAsset(entry.dir, "AppIcon.png", entry.icon, upstream, filepath.Join("docs", "assets", entry.icon)); err != nil {
			return err
		}
		for _, name := range []string{"LICENSE", "NOTICE"} {
			if err := writeAppAsset(entry.dir, "upstream-"+name, "upstream-"+name, upstream, name); err != nil {
				return err
			}
		}
	}
	for _, name := range bridgeRuntimeFiles {
		data, err := bridgeassets.Files.ReadFile(name)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(start, name), data, 0644); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(stop, "stop.vbs"), []byte(stopScript), 0644)
}

func copyInstaller(stopDir string) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	return copyFile(executable, filepath.Join(stopDir, stopExecutable))
}

func writeAppAsset(dir, name, embedded, upstream, override string) error {
	target := filepath.Join(dir, name)
	if upstream != "" {
		return copyFile(filepath.Join(upstream, override), target)
	}
	data, err := bridgeassets.Files.ReadFile("distribution/" + embedded)
	if err != nil {
		return err
	}
	return os.WriteFile(target, data, 0644)
}

func copyFile(source, target string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, err = io.Copy(output, input)
	return errors.Join(err, output.Close())
}
