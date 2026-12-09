package plugin

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestPackageRuntime(t *testing.T) {
	binaryName := "go-echo"
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}
	binaryPath := filepath.Join(t.TempDir(), binaryName)
	build := exec.Command("go", "build", "-o", binaryPath, "../../plugins/examples/go-echo")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go echo: %v\n%s", err, output)
	}

	manifest := Manifest{
		Name:    "go-echo",
		Version: "1.0.0",
		Runtime: Runtime{
			Type:                 RuntimeBinary,
			Entrypoint:           binaryName,
			StartTimeoutSeconds:  10,
			InvokeTimeoutSeconds: 5,
		},
	}
	manifestData, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}

	var archive bytes.Buffer
	zipWriter := zip.NewWriter(&archive)
	manifestFile, err := zipWriter.Create("plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manifestFile.Write(manifestData); err != nil {
		t.Fatal(err)
	}
	binaryHeader := &zip.FileHeader{Name: binaryName, Method: zip.Deflate}
	binaryHeader.SetMode(0o755)
	binaryFile, err := zipWriter.CreateHeader(binaryHeader)
	if err != nil {
		t.Fatal(err)
	}
	binaryData, err := os.ReadFile(binaryPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := binaryFile.Write(binaryData); err != nil {
		t.Fatal(err)
	}
	if err := zipWriter.Close(); err != nil {
		t.Fatal(err)
	}

	packageData := archive.Bytes()
	parsed, err := ParsePackage(packageData, "go-echo.ofp")
	if err != nil {
		t.Fatalf("ParsePackage: %v", err)
	}
	if parsed.Name != "go-echo" || parsed.Runtime.Entrypoint != binaryName {
		t.Fatalf("unexpected manifest: %+v", parsed)
	}

	client := NewClient(parsed, "go-echo.ofp", packageData)
	if err := client.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	output, err := client.Invoke(ctx, []byte("hello omniflux"))
	if err != nil || string(output.GetOutput()) != "hello omniflux" {
		t.Fatalf("Invoke = %+v, %v", output, err)
	}
}

func TestParsePackageRequiresOfpExtension(t *testing.T) {
	if _, err := ParsePackage([]byte{}, "plugin.zip"); err == nil {
		t.Fatal("ParsePackage accepted non-.ofp package")
	}
}
