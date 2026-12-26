$ErrorActionPreference = "Stop"

$env:GOOS = "linux"
$env:GOARCH = "amd64"
$env:CGO_ENABLED = "0"

go build -trimpath -ldflags="-s -w" -o bootstrap .
if ($LASTEXITCODE -ne 0) {
    Write-Error "go build failed (exit code $LASTEXITCODE). lambda-handler.zip was not updated."
    exit 1
}

~\Go\Bin\build-lambda-zip.exe -o lambda-handler.zip bootstrap
if ($LASTEXITCODE -ne 0) {
    Write-Error "build-lambda-zip failed (exit code $LASTEXITCODE)."
    exit 1
}
