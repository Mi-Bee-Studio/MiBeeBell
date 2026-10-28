package secret

import "encoding/base64"

func b64Std(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
