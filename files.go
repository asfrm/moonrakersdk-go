package moonraker

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// FileService provides access to file management endpoints.
type FileService struct {
	client *Client
}

// NewFileService creates a new file service.
func NewFileService(client *Client) *FileService {
	return &FileService{client: client}
}

// ListFiles lists available GCode files.
func (s *FileService) ListFiles(ctx context.Context, root string) (*FileListResponse, error) {
	path := "/server/files/list"
	if root != "" {
		path += "?root=" + url.QueryEscape(root)
	}

	var files []FileInfo
	if err := s.client.doRequest(ctx, http.MethodGet, path, nil, &files); err != nil {
		return nil, fmt.Errorf("failed to list files: %w", err)
	}
	return &FileListResponse{Files: files}, nil
}

// ListGCodeFiles lists GCode files in the gcodes root.
func (s *FileService) ListGCodeFiles(ctx context.Context) (*FileListResponse, error) {
	return s.ListFiles(ctx, "gcodes")
}

// GetFileMetadata retrieves metadata about a specific file.
func (s *FileService) GetFileMetadata(ctx context.Context, filename string) (*FileMetadata, error) {
	path := "/server/files/metadata?filename=" + url.QueryEscape(filename)

	var metadata FileMetadata
	if err := s.client.doRequest(ctx, http.MethodGet, path, nil, &metadata); err != nil {
		return nil, fmt.Errorf("failed to get file metadata: %w", err)
	}
	return &metadata, nil
}

// UploadOptions represents options for file upload.
type UploadOptions struct {
	Filename string
	FilePath string // Local file path

	// FileData provides data directly. An io.ReadCloser is closed by Upload
	// and should support closing concurrently with a blocked Read.
	FileData io.Reader

	// Size is the byte count for FileData, when known. A zero value lets
	// Upload infer the size from readers with Len, or send an unknown length.
	Size       int64
	StartPrint bool   // Ask Moonraker to start printing after upload.
	Root       string // Target root. Moonraker defaults to gcodes.
	Path       string // Directory relative to Root.
	Room       string // Deprecated: use Root. Retained as an alias for Root.
}

// Upload uploads a file and returns Moonraker's storage and print result.
func (s *FileService) Upload(ctx context.Context, opts UploadOptions) (*UploadResult, error) {
	if timeout := s.client.httpClient.Timeout; timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var closer io.Closer
	var size int64 = -1
	fileReader := opts.FileData
	fileName := opts.Filename
	if opts.FilePath != "" {
		file, err := os.Open(opts.FilePath)
		if err != nil {
			return nil, fmt.Errorf("failed to open file: %w", err)
		}
		closer = file
		fileReader = file
		if fileName == "" {
			fileName = filepath.Base(opts.FilePath)
		}
		info, err := file.Stat()
		if err != nil {
			_ = file.Close()
			return nil, fmt.Errorf("failed to stat file: %w", err)
		}
		if info.Mode().IsRegular() {
			size = info.Size()
		}
	} else if fileReader != nil {
		closer, _ = fileReader.(io.Closer)
		if opts.Size > 0 {
			size = opts.Size
		} else if reader, ok := fileReader.(interface{ Len() int }); ok {
			size = int64(reader.Len())
		}
	} else {
		return nil, fmt.Errorf("either FilePath or FileData must be provided")
	}

	body := &uploadBody{ctx: ctx, closer: closer}
	defer func() { _ = body.Close() }()
	if closer != nil {
		// Interrupt a blocked source read before the transport waits for it.
		stop := context.AfterFunc(ctx, func() { _ = body.Close() })
		defer stop()
	}
	if fileName == "" || strings.ContainsAny(fileName, "\r\n") {
		return nil, fmt.Errorf("invalid upload filename")
	}
	if opts.Size < 0 {
		return nil, fmt.Errorf("upload size cannot be negative")
	}

	// Generate only the multipart framing in memory. The file reader is
	// inserted between the part header and the closing boundary.
	var framing bytes.Buffer
	writer := multipart.NewWriter(&framing)
	root := opts.Root
	if root == "" {
		root = opts.Room
	}
	print := ""
	if opts.StartPrint {
		print = "true"
	}
	fields := []struct{ name, value string }{
		{"root", root},
		{"path", opts.Path},
		{"print", print},
	}
	for _, field := range fields {
		if field.value != "" {
			if err := writer.WriteField(field.name, field.value); err != nil {
				return nil, fmt.Errorf("failed to write %s field: %w", field.name, err)
			}
		}
	}
	if _, err := writer.CreateFormFile("file", fileName); err != nil {
		return nil, fmt.Errorf("failed to create form file: %w", err)
	}
	split := framing.Len()
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("failed to close multipart writer: %w", err)
	}

	if size >= 0 {
		if size > math.MaxInt64-int64(framing.Len()) {
			return nil, fmt.Errorf("upload size exceeds the HTTP content length limit")
		}
		fileReader = io.LimitReader(fileReader, size)
	}
	body.reader = io.MultiReader(bytes.NewReader(framing.Bytes()[:split]), fileReader, bytes.NewReader(framing.Bytes()[split:]))

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.client.baseURL+"/server/files/upload", body)
	if err != nil {
		return nil, fmt.Errorf("failed to create upload request: %w", err)
	}
	if size >= 0 {
		req.ContentLength = size + int64(framing.Len())
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())

	var response struct {
		Item         FileItem `json:"item"`
		PrintStarted *bool    `json:"print_started"`
		PrintQueued  *bool    `json:"print_queued"`
		Action       string   `json:"action"`
	}
	if err := s.client.execute(req, &response, true); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("failed to upload file: %w", err)
	}
	if response.Item.Path == "" || response.Item.Root == "" || response.PrintStarted == nil || response.PrintQueued == nil {
		return nil, fmt.Errorf("upload response missing item or print flags")
	}
	return &UploadResult{
		Item: response.Item, PrintStarted: *response.PrintStarted,
		PrintQueued: *response.PrintQueued, Action: response.Action,
	}, nil
}

type uploadBody struct {
	ctx    context.Context
	reader io.Reader
	closer io.Closer
	once   sync.Once
	err    error
}

func (b *uploadBody) Read(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	return b.reader.Read(p)
}

func (b *uploadBody) Close() error {
	b.once.Do(func() {
		if b.closer != nil {
			b.err = b.closer.Close()
		}
	})
	return b.err
}

// DeleteFile deletes a file given its root-qualified path, e.g. gcodes/example.gcode.
func (s *FileService) DeleteFile(ctx context.Context, filename string) error {
	root, path, _ := strings.Cut(filename, "/")
	_, err := s.Delete(ctx, root, path)
	return err
}

// Delete deletes a file by root and relative path and returns Moonraker's result.
func (s *FileService) Delete(ctx context.Context, root, filename string) (*DeleteResult, error) {
	if !fs.ValidPath(root) || root == "." || strings.Contains(root, "/") || !fs.ValidPath(filename) || filename == "." {
		return nil, fmt.Errorf("delete requires a root and a relative file path")
	}
	segments := strings.Split(filename, "/")
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	path := "/server/files/" + url.PathEscape(root) + "/" + strings.Join(segments, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, s.client.baseURL+path, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create delete request: %w", err)
	}
	var result DeleteResult
	if err := s.client.execute(req, &result, true); err != nil {
		return nil, fmt.Errorf("failed to delete file: %w", err)
	}
	if result.Item.Path == "" || result.Item.Root == "" {
		return nil, fmt.Errorf("delete response missing item")
	}
	return &result, nil
}
