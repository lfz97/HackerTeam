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

// view_image 工具：让多模态模型按路径读取本地图片，一次调用一张。
//
// 图片不能随 tool 消息返回——Chat Completions 的 tool 结果只能是字符串，图片
// ContentParts 会被适配器丢弃。所以工具只做校验+压缩，把压缩版的临时路径回给
// 回调；真正把图片送进模型的是 AfterTool 回调（engine 包的 viewSteerAfterTool）：
// 它读临时文件、组装成一条 user 消息排进当前 run，读完即删。

// ViewImageToolName 是模型可见的工具名。
const ViewImageToolName string = "view_image"

const viewDescription = `Load a local image file so you can see its contents.
One path per call; to view several images, call this tool once per image.
The image is delivered to you in a follow-up user message after this tool result.
Large images are automatically downscaled and re-encoded to fit; the Note field tells you what changed, so small text may be less legible than in the original.
The original file may be at most 32 MB. Files are identified by their content, not by extension; supported: png, jpeg, webp, gif (first frame).
Use this only for images. For text or code files use read_file instead.`

// view_image 工具结果里的键。
const (
	viewPathKey   = "Path"   // 模型传入的原始路径
	viewFormatKey = "Format" // 压缩输出的格式（png/jpeg）
	viewFileKey   = "File"   // 压缩版临时文件路径，回调读取后即删
	viewNoteKey   = "Note"   // 压缩做了什么（缩放/重编码），无变化时不存在
	viewFailedKey = "Failed" // 图片没能送进模型时的原因
)

// viewRequest 是 view_image 的入参；字段说明直接成为给模型看的 schema。
type viewRequest struct {
	Path string `json:"Path" jsonschema:"description=Local image file path, absolute or relative to the current working directory."`
}

// ViewImageResult 是 view_image 校验并压缩后的一张图片：Path 是原始路径，File 是压缩版
// 临时文件（回调读它），Format 是压缩输出格式。
type ViewImageResult struct {
	Path   string
	File   string
	Format string
}

// ViewImage 校验一个图片路径（存在、体积、内容确实是受支持的图片格式），压缩到预算内
// 写入临时文件，返回原始路径与临时文件路径。校验或压缩失败直接返回 error——
// 单路径调用没有"部分成功"，错误文本就是给模型看的失败原因。
func ViewImage(ctx context.Context, req viewRequest) (map[string]string, error) {
	path := strings.TrimSpace(req.Path)
	if path == "" {
		return nil, errors.New("`Path` cannot be empty")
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

// viewFormats 把魔数探测出的 MIME 映射为格式名（白名单与框架 AddImageFilePath
// 一致）。jpg 统一成 jpeg：有的 provider 不认 image/jpg。
var viewFormats = map[string]string{
	"image/png":  "png",
	"image/jpeg": "jpeg",
	"image/webp": "webp",
	"image/gif":  "gif",
}

// checkImage 校验一个路径是不是可处理的图片：存在、不是目录、原始体积在硬上限内、
// 内容确实是受支持的图片格式。只读文件头做魔数探测，全文随后读入压缩。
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
	kind, _ := filetype.Match(head[:n]) // 识别不出时 kind 是 Unknown，不靠 err 区分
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

// ParseViewImageResult 从 view_image 的工具结果里取出压缩版临时文件与格式。不是 view_image 的
// 结果、或没有可投递的文件时 ok=false，调用方不应投递。
func ParseViewImageResult(result any) (ViewImageResult, bool) {
	m, ok := result.(map[string]string)
	if !ok || m[viewFileKey] == "" || m[viewFormatKey] == "" {
		return ViewImageResult{}, false
	}
	return ViewImageResult{Path: m[viewPathKey], File: m[viewFileKey], Format: m[viewFormatKey]}, true
}

// ViewImageUndelivered 是图片没能送进模型时替换上去的工具结果：不带 File，Failed
// 说明原因——让模型知道它没有看到图，而不是基于不存在的视觉信息继续推理。
func ViewImageUndelivered(err error) map[string]string {
	return map[string]string{
		viewFailedKey: "image was not delivered to the model: " + err.Error(),
	}
}

// GetViewImageTools 返回 view_image 工具。只有开启 model.vision 时才注册给主 Agent。
func GetViewImageTools() []tool.Tool {
	return []tool.Tool{function.NewFunctionTool(
		ViewImage,
		function.WithName(ViewImageToolName),
		function.WithDescription(viewDescription),
	)}
}
