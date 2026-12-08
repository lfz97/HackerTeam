package functionTools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/h2non/filetype"
	"trpc.group/trpc-go/trpc-agent-go/tool"
	"trpc.group/trpc-go/trpc-agent-go/tool/function"
)

const ViewImageToolName string = "view_image"

const viewDescription = `Load a local image file so you can see its contents.
One path per call; to view several images, call this tool once per image.
The image is delivered to you in a follow-up user message after this tool result.
Large images are automatically downscaled and re-encoded to fit; the note field tells you what changed, so small text may be less legible than in the original.
The original file may be at most 32 MB. Files are identified by their content, not by extension; supported: png, jpeg, webp, gif (first frame).
Use this only for images. For text or code files use read_file instead.`

const (
	viewPathKey   = "path"
	viewFormatKey = "format"
	viewFileKey   = "file" // 压缩版临时文件路径，AfterTool 回调读取后删除
	viewNoteKey   = "note"
	viewFailedKey = "failed"
)

type viewRequest struct {
	Path string `json:"path" jsonschema:"description=Local image file path, absolute or relative to the current working directory."`
}

// ViewImageResult 表示已校验并压缩待投递的图片临时文件信息。
type ViewImageResult struct {
	Path   string
	File   string
	Format string
}

// ViewImage 校验并压缩本地图片至临时文件，由 AfterTool 回调读取投递并删除。
func ViewImage(ctx context.Context, req viewRequest) (map[string]string, error) {
	path := strings.TrimSpace(req.Path)
	if path == "" {
		return nil, errors.New("`path` cannot be empty")
	}
	format, err := checkImage(path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out, outFormat, note, err := compressImage(data, format)
	if err != nil {
		return nil, err
	}
	tmp, err := writeTempImage(out, outFormat)
	if err != nil {
		return nil, err
	}
	result := map[string]string{
		viewPathKey:   path,
		viewFormatKey: outFormat,
		viewFileKey:   tmp,
	}
	if note != "" {
		result[viewNoteKey] = note
	}
	return result, nil
}

// viewFormats 将魔数 MIME 映射为标准格式名（jpg 统一为 jpeg 以兼容部分 provider）。
var viewFormats = map[string]string{
	"image/png":  "png",
	"image/jpeg": "jpeg",
	"image/webp": "webp",
	"image/gif":  "gif",
}

// checkImage 校验路径有效性、体积上限及文件头魔数对应的图片格式。
func checkImage(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", errors.New("path is a directory")
	}
	if info.Size() > maxInputBytes {
		return "", fmt.Errorf("image too large: %d bytes (max %d)", info.Size(), maxInputBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	head := make([]byte, 512)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", err
	}
	kind, _ := filetype.Match(head[:n]) // filetype.Match 未识别时返回 Unknown 而非 error
	mime := kind.MIME.Value
	if mime == "" {
		mime = "unrecognized content"
	}
	format, ok := viewFormats[mime]
	if !ok {
		return "", fmt.Errorf("unsupported image type %q (supported: png, jpeg, webp, gif)", mime)
	}
	return format, nil
}

// ParseViewImageResult 从工具结果中提取可投递的临时图片路径与格式。
func ParseViewImageResult(result any) (ViewImageResult, bool) {
	m, ok := result.(map[string]string)
	if !ok || m[viewFileKey] == "" || m[viewFormatKey] == "" {
		return ViewImageResult{}, false
	}
	return ViewImageResult{Path: m[viewPathKey], File: m[viewFileKey], Format: m[viewFormatKey]}, true
}

// ViewImageUndelivered 构造图片投递失败时的占位结果，明确告知模型未能查看该图。
func ViewImageUndelivered(err error) map[string]string {
	return map[string]string{
		viewFailedKey: "image was not delivered to the model: " + err.Error(),
	}
}

// GetViewImageTools 返回 view_image 工具（仅在启用 model.vision 时注册）。
func GetViewImageTools() []tool.Tool {
	return []tool.Tool{function.NewFunctionTool(
		ViewImage,
		function.WithName(ViewImageToolName),
		function.WithDescription(viewDescription),
	)}
}
