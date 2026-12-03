package functionTools

// imagecompress.go view 工具的图片压缩：合法图片先压到预算内再交给模型。
// 全屏截图动辄 3MB+，不压缩会撞 provider 的单图/请求体上限；压缩后统一走
// 临时文件，回调读完即删，原文件不动。

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/gif" // 注册 gif 解码（取首帧）
	"image/jpeg"
	"os"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // 注册 webp 解码（标准库不支持）
)

const (
	// maxInputBytes 是原始文件硬上限：超过直接拒，防止解码撑爆内存。
	maxInputBytes = 32 << 20
	// maxInputPixels 是像素数护栏：全量解码前先读头，超大图直接拒。
	maxInputPixels = 40_000_000
	// maxOutputBase64Bytes 是压缩输出的体积预算（base64 后）。取 2MB：
	// 远低于各家单图上限，也压低逐轮重发与 session 落盘的体量。
	maxOutputBase64Bytes = 2_000_000
	// maxOutputDim 是压缩输出的长边上限（provider 都会再缩放，更大无收益）。
	maxOutputDim = 2000
	// jpegQuality 是重编码质量：截屏文字在此质量下仍可读，体积足够小。
	jpegQuality = 80
)

// compressImage 把一张已校验的图片压到预算内：长边先缩到 maxOutputDim，重编码
// 为 JPEG；仍超预算就按 0.75 缩尺寸重试（每次都从原图缩放，避免累积损失）。
// 已在预算内且尺寸不超的图原样返回（不重编码损失）。返回压缩字节、输出格式
// 与变化说明。
func compressImage(data []byte, srcFormat string) ([]byte, string, string, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", "", fmt.Errorf("decode image header: %w", err)
	}
	if cfg.Width*cfg.Height > maxInputPixels {
		return nil, "", "", fmt.Errorf("image dimensions too large: %dx%d (max %d pixels)", cfg.Width, cfg.Height, maxInputPixels)
	}
	if cfg.Width <= maxOutputDim && cfg.Height <= maxOutputDim &&
		base64.StdEncoding.EncodedLen(len(data)) <= maxOutputBase64Bytes {
		return data, srcFormat, "", nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", "", fmt.Errorf("decode image: %w", err)
	}
	origW, origH := img.Bounds().Dx(), img.Bounds().Dy()

	w, h := origW, origH
	if w > maxOutputDim || h > maxOutputDim {
		if w >= h {
			h = h * maxOutputDim / w
			w = maxOutputDim
		} else {
			w = w * maxOutputDim / h
			h = maxOutputDim
		}
	}
	for {
		src := img
		if w != origW || h != origH {
			dst := image.NewRGBA(image.Rect(0, 0, w, h))
			draw.CatmullRom.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Over, nil)
			src = dst
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, src, &jpeg.Options{Quality: jpegQuality}); err != nil {
			return nil, "", "", fmt.Errorf("encode jpeg: %w", err)
		}
		out := buf.Bytes()
		if base64.StdEncoding.EncodedLen(len(out)) <= maxOutputBase64Bytes {
			return out, "jpeg", compressionNote(origW, origH, w, h, srcFormat, len(data), len(out)), nil
		}
		if w <= 256 && h <= 256 {
			return nil, "", "", fmt.Errorf("cannot compress image under %d bytes (base64)", maxOutputBase64Bytes)
		}
		w, h = w*3/4, h*3/4
		if w < 1 {
			w = 1
		}
		if h < 1 {
			h = 1
		}
	}
}

// compressionNote 给模型说明压缩做了什么（尺寸/格式变化），无变化返回空串。
func compressionNote(origW, origH, w, h int, srcFormat string, origBytes, outBytes int) string {
	var note string
	if w != origW || h != origH {
		note = fmt.Sprintf("resized %dx%d -> %dx%d", origW, origH, w, h)
	}
	if srcFormat != "jpeg" {
		if note != "" {
			note += ", "
		}
		note += fmt.Sprintf("re-encoded %s -> jpeg", srcFormat)
	}
	if note != "" {
		note += fmt.Sprintf(" (%d KB -> %d KB)", origBytes/1024, outBytes/1024)
	}
	return note
}

// writeTempImage 把压缩结果写进临时文件，返回路径。回调读完即删；
// 失败路径由调用方清理，进程崩溃遗留的文件落在系统临时目录。
func writeTempImage(data []byte, format string) (string, error) {
	f, err := os.CreateTemp("", "hyperbot-view-*."+format)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
