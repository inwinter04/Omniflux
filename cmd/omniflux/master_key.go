package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"

	"github.com/inwinter04/omniflux/internal/kms"
)

// runMasterKeyWrap 只向 stdout 输出一行赋值语句；明文数据密钥和 KMS 请求细节都不落盘。
func runMasterKeyWrap(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) != 0 {
		return fmt.Errorf("master-key wrap takes no arguments")
	}
	ciphertext, err := kms.WrapFromEnv(ctx)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "OMNIFLUX_MASTER_KEY_CIPHERTEXT=%s\n", base64.StdEncoding.EncodeToString(ciphertext))
	return err
}
