package moonraker

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func fixtureResponse(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}
}

func TestPrinterStatusNestedResult(t *testing.T) {
	const query = "webhooks&print_stats&display_status&virtual_sdcard&toolhead&fan&extruder&heater_bed"
	const body = `{"result":{"eventtime":123,"status":{"webhooks":{"state":"ready"},"print_stats":{"state":"printing","filename":"fixture.gcode"}}}}`
	m := New("http://printer", WithHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.Path != "/printer/objects/query" || r.URL.RawQuery != query {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.RequestURI())
		}
		return fixtureResponse(http.StatusOK, body), nil
	})}))
	status, err := m.GetPrinterStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.WebhooksState != "ready" || status.PrintState != "printing" || status.Filename != "fixture.gcode" {
		t.Fatalf("unexpected status %+v", status)
	}
}

func TestNewClient(t *testing.T) {
	c := NewClient("http://192.168.1.100")
	if c == nil {
		t.Fatal("expected non-nil client")
	}
	if c.baseURL != "http://192.168.1.100" {
		t.Errorf("expected baseURL=http://192.168.1.100, got %s", c.baseURL)
	}
	if c.httpClient.Timeout.String() != "30s" {
		t.Errorf("expected 30s timeout, got %s", c.httpClient.Timeout)
	}
}

func TestNewClientWithOptions(t *testing.T) {
	c := NewClient("http://192.168.1.100",
		WithAPIKey("test-key"),
		WithTimeout(60*time.Second),
	)
	if c.apiKey != "test-key" {
		t.Errorf("expected apiKey=test-key, got %s", c.apiKey)
	}
	if c.httpClient.Timeout.String() != "1m0s" {
		t.Errorf("expected 1m0s timeout, got %s", c.httpClient.Timeout)
	}
}

func TestNewMoonraker(t *testing.T) {
	m := New("http://192.168.1.100")
	if m == nil {
		t.Fatal("expected non-nil Moonraker")
	}
	if m.Client == nil {
		t.Error("expected non-nil Client")
	}
	if m.Printer == nil {
		t.Error("expected non-nil Printer service")
	}
	if m.Files == nil {
		t.Error("expected non-nil Files service")
	}
	if m.Commands == nil {
		t.Error("expected non-nil Commands service")
	}
	if m.Server == nil {
		t.Error("expected non-nil Server service")
	}
}

func TestEncodeQueryParams(t *testing.T) {
	params := QueryParams{
		"name":   "test",
		"count":  5,
		"active": true,
	}
	encoded := EncodeQueryParams(params)
	if encoded == "" {
		t.Error("expected non-empty encoded params")
	}
}

func TestAPIError(t *testing.T) {
	err := &APIError{StatusCode: 404, Message: "not found"}
	expected := "moonraker API error: HTTP 404 - not found"
	if err.Error() != expected {
		t.Errorf("expected %q, got %q", expected, err.Error())
	}
}

func TestConstants(t *testing.T) {
	if KlippyStateReady != "ready" {
		t.Errorf("KlippyStateReady = %q, want %q", KlippyStateReady, "ready")
	}
	if PrintStatePrinting != "printing" {
		t.Errorf("PrintStatePrinting = %q, want %q", PrintStatePrinting, "printing")
	}
	if CommandPause != "pause" {
		t.Errorf("CommandPause = %q, want %q", CommandPause, "pause")
	}
}

func TestQueryObjects(t *testing.T) {
	m := New("http://printer", WithHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if got, want := r.URL.RawQuery, "webhooks&temperature_sensor+chamber"; got != want {
			t.Errorf("query = %q, want %q", got, want)
		}
		return fixtureResponse(http.StatusOK, `{"result":{"eventtime":123,"status":{"webhooks":{"state":"ready"}}}}`), nil
	})}))
	result, err := m.Printer.QueryObjectsWithParams(context.Background(), []string{"webhooks", "temperature_sensor chamber"})
	if err != nil || result.EventTime != 123 || result.Status["webhooks"] == nil {
		t.Fatalf("query result = %+v, %v", result, err)
	}
}

func TestPrinterStatusRejectsMissingEnvelopes(t *testing.T) {
	for _, body := range []string{
		`{}`,
		`{"eventtime":123,"status":{"print_stats":{"state":"printing"}}}`,
		`{"result":null}`,
		`{"result":{"eventtime":123}}`,
		`{"result":{"eventtime":123,"status":null}}`,
		`{"result":{"status":{}}}`,
	} {
		t.Run(body, func(t *testing.T) {
			m := New("http://printer", WithHTTPClient(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return fixtureResponse(http.StatusOK, body), nil
			})}))
			if status, err := m.GetPrinterStatus(context.Background()); status != nil || err == nil {
				t.Fatalf("printer status = %+v, %v, want an error", status, err)
			}
		})
	}
}

func TestFileAPIResults(t *testing.T) {
	const root = "test root+&"
	const filename = "sub folder/part #1+?%.gcode"
	m := New("http://printer", WithHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/server/files/list":
			if got := r.URL.Query().Get("root"); got != root {
				t.Errorf("list root = %q", got)
			}
			return fixtureResponse(http.StatusOK, `{"result":[{"path":"sub folder/part #1+?%.gcode","size":5,"modified":123.5,"permissions":"rw"}]}`), nil
		case "/server/files/metadata":
			if got := r.URL.Query().Get("filename"); got != filename || len(r.URL.Query()) != 1 {
				t.Errorf("metadata query = %q", r.URL.RawQuery)
			}
			return fixtureResponse(http.StatusOK, `{"result":{"filename":"sub folder/part #1+?%.gcode","size":5}}`), nil
		case "/server/files/" + root + "/" + filename:
			if r.Method != http.MethodDelete || r.URL.RawQuery != "" || r.URL.Fragment != "" {
				t.Errorf("unexpected delete request %s %s", r.Method, r.URL)
			}
			return fixtureResponse(http.StatusOK, `{"item":{"root":"test root+&","path":"sub folder/part #1+?%.gcode","size":0,"modified":0,"permissions":""},"action":"delete_file"}`), nil
		default:
			t.Errorf("unexpected path %s", r.URL)
			return fixtureResponse(http.StatusNotFound, ""), nil
		}
	})}))
	ctx := context.Background()
	list, err := m.Files.ListFiles(ctx, root)
	if err != nil || len(list.Files) != 1 || list.Files[0].Path != filename || list.Files[0].Permissions != "rw" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	metadata, err := m.Files.GetFileMetadata(ctx, filename)
	if err != nil || metadata.Filename != filename || metadata.Size != 5 {
		t.Fatalf("metadata = %+v, %v", metadata, err)
	}
	deleted, err := m.Files.Delete(ctx, root, filename)
	if err != nil || deleted.Item.Path != filename || deleted.Item.Root != root || deleted.Action != "delete_file" {
		t.Fatalf("delete result = %+v, %v", deleted, err)
	}
	if err := m.Files.DeleteFile(ctx, root+"/"+filename); err != nil {
		t.Fatalf("root-qualified delete: %v", err)
	}
}

func TestUploadResponses(t *testing.T) {
	for _, tc := range []struct {
		name, flags     string
		started, queued bool
		wrapped         bool
	}{
		{name: "stored", flags: `"print_started":false,"print_queued":false`},
		{name: "queued", flags: `"print_started":false,"print_queued":true`, queued: true},
		{name: "started", flags: `"print_started":true,"print_queued":false`, started: true, wrapped: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const data = "G28\n"
			const filename = "part #1+?.gcode"
			const dir = "folder +#?"
			m := New("http://printer", WithHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				defer func() { _ = r.Body.Close() }()
				if r.Method != http.MethodPost || r.URL.Path != "/server/files/upload" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				wireBody, err := io.ReadAll(r.Body)
				if err != nil || int64(len(wireBody)) != r.ContentLength {
					t.Fatalf("upload body size = %d, Content-Length = %d, error = %v", len(wireBody), r.ContentLength, err)
				}
				r.Body = io.NopCloser(bytes.NewReader(wireBody))
				in, err := r.MultipartReader()
				if err != nil {
					t.Fatal(err)
				}
				fields := map[string]string{}
				for {
					part, err := in.NextPart()
					if err == io.EOF {
						break
					}
					if err != nil {
						t.Fatal(err)
					}
					value, err := io.ReadAll(part)
					if err != nil {
						t.Fatal(err)
					}
					fields[part.FormName()] = string(value)
					if part.FormName() == "file" && part.FileName() != filename {
						t.Errorf("filename = %q", part.FileName())
					}
				}
				if fields["file"] != data || fields["root"] != "gcodes" || fields["path"] != dir || fields["print"] != "true" || len(fields) != 4 {
					t.Errorf("multipart fields = %v", fields)
				}
				result := `{"item":{"path":"folder +#?/part #1+?.gcode","root":"gcodes","size":4,"permissions":"rw"},"action":"create_file",` + tc.flags + "}"
				if tc.wrapped {
					result = `{"result":` + result + "}"
				}
				return fixtureResponse(http.StatusCreated, result), nil
			})}))
			got, err := m.Files.Upload(context.Background(), UploadOptions{Filename: filename, FileData: strings.NewReader(data), Root: "gcodes", Path: dir, StartPrint: true})
			if err != nil || got.Item.Path != dir+"/"+filename || got.Item.Size != 4 || got.Action != "create_file" || got.PrintStarted != tc.started || got.PrintQueued != tc.queued {
				t.Fatalf("upload result = %+v, %v", got, err)
			}
		})
	}
}

type limitedUploadSource struct {
	readBytes int
	closed    bool
}

func (s *limitedUploadSource) Read(buf []byte) (int, error) {
	if s.readBytes >= 64<<10 {
		return 0, errors.New("SDK read too much of upload fixture")
	}
	s.readBytes += len(buf)
	clear(buf)
	return len(buf), nil
}

func (s *limitedUploadSource) Close() error {
	s.closed = true
	return nil
}

func TestKnownLengthUploadStreamsAndCancels(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	const size = 1 << 30
	src := &limitedUploadSource{}
	m := New("http://printer", WithHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		defer func() { _ = r.Body.Close() }()
		if src.readBytes != 0 || r.ContentLength <= size || r.ContentLength > size+4096 {
			t.Errorf("before sending upload read %d bytes, HTTP length %d", src.readBytes, r.ContentLength)
		}
		buf := make([]byte, 4096)
		for src.readBytes == 0 {
			if _, err := r.Body.Read(buf); err != nil {
				return nil, err
			}
		}
		cancel()
		_, err := r.Body.Read(buf)
		return nil, err
	})}))
	_, err := m.Files.Upload(ctx, UploadOptions{Filename: "fixture.gcode", FileData: src, Size: size})
	if !errors.Is(err, context.Canceled) || !src.closed || src.readBytes != 4096 {
		t.Fatalf("upload read %d bytes, closed = %v, error = %v", src.readBytes, src.closed, err)
	}
}

func TestWaitForKlippyDeadline(t *testing.T) {
	for _, test := range []struct {
		name                     string
		inFlight, callerDeadline bool
	}{
		{"request timeout", true, false},
		{"caller timeout during retry", false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := New("http://printer", WithHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if test.inFlight {
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				return fixtureResponse(http.StatusOK, `{"result":{"klippy_state":"startup"}}`), nil
			})}))
			ctx := context.Background()
			timeout := 25 * time.Millisecond
			if test.callerDeadline {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, timeout)
				defer cancel()
				timeout = 5 * time.Second
			}
			start := time.Now()
			if err := m.WaitForKlippy(ctx, timeout); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("WaitForKlippy = %v, want deadline exceeded", err)
			}
			if elapsed := time.Since(start); elapsed > time.Second {
				t.Fatalf("readiness overran its deadline, elapsed %s", elapsed)
			}
		})
	}
}

func TestRedirectAndOversizedResponseRejected(t *testing.T) {
	for _, test := range []struct {
		name string
		code int
		body string
	}{
		{"redirect", http.StatusTemporaryRedirect, ""},
		{"oversized", http.StatusOK, strings.Repeat("x", maxResponseBytes+1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls int
			client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				resp := fixtureResponse(test.code, test.body)
				resp.Header = http.Header{"Location": []string{"http://different-printer/server/info"}}
				return resp, nil
			})}
			if err := New("http://printer", WithHTTPClient(client)).Connect(context.Background()); err == nil || calls != 1 {
				t.Fatalf("Connect made %d transport calls, error = %v", calls, err)
			}
		})
	}
}

type signaledReader struct {
	*io.PipeReader
	reading chan struct{}
}

func (r signaledReader) Read(p []byte) (int, error) {
	close(r.reading)
	return r.PipeReader.Read(p)
}

func TestUploadCancellationUnblocksBodyRead(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer func() { _ = clientConn.Close() }()
	defer func() { _ = serverConn.Close() }()
	go func() {
		req, err := http.ReadRequest(bufio.NewReader(serverConn))
		if err == nil {
			_, _ = io.Copy(io.Discard, req.Body)
			_ = req.Body.Close()
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader, writer := io.Pipe()
	defer func() { _ = writer.Close() }()
	src := signaledReader{PipeReader: reader, reading: make(chan struct{})}
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) { return clientConn, nil },
	}}
	m := New("http://printer", WithHTTPClient(client))
	result := make(chan error, 1)
	go func() {
		_, err := m.Files.Upload(ctx, UploadOptions{Filename: "fixture.gcode", FileData: src, Size: 1})
		result <- err
	}()

	select {
	case <-src.reading:
	case <-time.After(2 * time.Second):
		t.Fatal("transport never reached the blocked file read")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("upload = %v, want cancellation", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("upload did not return after cancellation")
	}
}
