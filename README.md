# moonrakersdk-go

Go client library for the [Moonraker](https://moonraker.readthedocs.io/) API — the control API for [Klipper](https://www.klipper3d.org/) 3D printer firmware.

> AI Generated.

## Features

- Server, machine and configuration information
- Printer object and status queries
- File and job management
- Typed request/response structures

## Install

```sh
go get github.com/asfrm/moonrakersdk-go
```

## HTTP compatibility

`GetPrinterStatus` expects the nested Moonraker object response and requires a print state. `Files.Upload` now returns `*UploadResult` in place of `*FileMetadata`. Inspect `Item`, `PrintStarted` and `PrintQueued`, then reconcile printer telemetry before marking a job active. Use `Files.GetFileMetadata` for slicer metadata. The error-only `UploadAndPrint` helper preserves its signature.

For streaming uploads, provide a file path or a reader with its exact byte count. The client closes a supplied read closer to interrupt a blocked transfer. Configure the target root with `Root` and a relative directory with `Path`. Supply a restricted transport with `WithHTTPClient` where device destinations must be limited. Redirects are rejected and responses are capped at 1 MiB.

## License

MIT — see [LICENSE](LICENSE).
