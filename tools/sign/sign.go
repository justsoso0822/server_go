package sign

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

func BuildParams(params map[string]any) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		if k == "" || k == "sign" {
			continue
		}
		if params[k] == nil {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%s", k, formatValue(params[k])))
	}
	return strings.Join(parts, "&")
}

func SHA256Hex(payload, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

func formatValue(v any) string {
	if v == nil {
		return ""
	}
	switch val := v.(type) {
	case string:
		return val
	case float64:
		return formatNumber(val, 64)
	case float32:
		// 用 32 位最短表示，尽量还原客户端按 float64 发过来的值。
		return formatNumber(float64(val), 32)
	case int, int8, int16, int32, int64:
		return fmt.Sprintf("%d", val)
	case uint, uint8, uint16, uint32, uint64:
		return fmt.Sprintf("%d", val)
	case bool:
		if val {
			return "true"
		}
		return "false"
	default:
		b, err := json.Marshal(val)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

// formatNumber 按 ECMAScript 的 Number.prototype.toString() 规则格式化浮点数，
// 与客户端 JavaScript 的 String(number) 保持一致，避免签名串因表示不同而对不上。
// bitSize 选择 32 位或 64 位的最短十进制表示。
func formatNumber(f float64, bitSize int) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		// JS 的 String(-0) 也是 "0"。
		return "0"
	}

	sign := ""
	if f < 0 {
		sign = "-"
		f = -f
	}

	// 先取最短科学计数法表示，例如 1.5e+00、1e-07、1.2345e+02。
	scientific := strconv.FormatFloat(f, 'e', -1, bitSize)
	mantissa, expPart, _ := strings.Cut(scientific, "e")
	exp, _ := strconv.Atoi(expPart)
	digits := strings.Replace(mantissa, ".", "", 1)
	k := len(digits)
	n := exp + 1

	switch {
	case k <= n && n <= 21:
		// 整数：数字后补 n-k 个 0。
		return sign + digits + strings.Repeat("0", n-k)
	case 0 < n && n <= 21:
		// 小数点在数字中间。
		return sign + digits[:n] + "." + digits[n:]
	case -6 < n && n <= 0:
		// 0.000... 形式。
		return sign + "0." + strings.Repeat("0", -n) + digits
	default:
		// 科学计数法：指数不补零，正指数带 +。
		out := digits[:1]
		if k > 1 {
			out += "." + digits[1:]
		}
		expOut := n - 1
		expSign := "+"
		if expOut < 0 {
			expSign = "-"
			expOut = -expOut
		}
		return sign + out + "e" + expSign + strconv.Itoa(expOut)
	}
}
