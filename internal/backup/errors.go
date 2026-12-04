package backup

import (
	"errors"
	"fmt"
)

var (
	// ErrPassphraseRequired 表示备份是加密的，导入时没给口令。
	ErrPassphraseRequired = errors.New("the backup is encrypted, a passphrase is required")
	// ErrBadPassphrase 表示加密备份打不开：口令不对，或文件开头就坏了（两者无从区分）。
	ErrBadPassphrase = errors.New("wrong passphrase, or the backup is damaged")
	// ErrTooNew 表示备份出自更新版本的面板（归档或加密格式更高），要先升级面板再导入。
	ErrTooNew = errors.New("the backup was made by a newer version of the panel, upgrade the panel first")
	// ErrBusy 表示已有一个备份在导入，或已就绪、等着面板重启后换上。
	ErrBusy = errors.New("another restore is in progress or waiting for the panel to restart")
	// ErrTooLarge 表示解包后的内容超过上限。
	ErrTooLarge = errors.New("the backup is too large")
)

// InvalidError 表示上传的文件不是可用的备份：格式不对、损坏、条目不安全（路径穿越、符号链接、重复）等。
// Msg 给管理员看，不含文件内容。
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return "invalid backup: " + e.Msg }

func invalid(format string, args ...any) error {
	return &InvalidError{Msg: fmt.Sprintf(format, args...)}
}

// InputError 表示请求的参数不合要求（如口令太短）。
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// known 报告 err 是不是本包已经分好类的错误：解包时库（gzip、tar）原样转交上来的错误要保留类别，其余才算"损坏"。
func known(err error) bool {
	var ie *InvalidError
	return errors.As(err, &ie) || errors.Is(err, ErrBadPassphrase) || errors.Is(err, ErrTooNew) || errors.Is(err, ErrTooLarge)
}
