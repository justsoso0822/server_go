package main

import "testing"

// normalizeRegistry 是 build / push / release / tags 共用的唯一归一化入口，
// 它的宽容度和严格度直接决定配置错误能在哪一步被发现。
func TestNormalizeRegistry(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "正常地址", raw: "ccr.ccs.tencentyun.com/justsoso-test", want: "ccr.ccs.tencentyun.com/justsoso-test"},
		{name: "带 https 协议头", raw: "https://ccr.ccs.tencentyun.com/justsoso-test", want: "ccr.ccs.tencentyun.com/justsoso-test"},
		{name: "带 http 协议头与尾斜杠", raw: "http://ccr.ccs.tencentyun.com/justsoso-test/", want: "ccr.ccs.tencentyun.com/justsoso-test"},
		{name: "多个尾斜杠", raw: "ccr.ccs.tencentyun.com/justsoso-test///", want: "ccr.ccs.tencentyun.com/justsoso-test"},
		{name: "首尾空白", raw: "  ccr.ccs.tencentyun.com/justsoso-test  ", want: "ccr.ccs.tencentyun.com/justsoso-test"},
		{name: "带端口", raw: "registry.example.com:5000/ns", want: "registry.example.com:5000/ns"},
		{name: "单段主机名", raw: "myregistry", want: "myregistry"},
		{name: "多级命名空间", raw: "ccr.ccs.tencentyun.com/team/app", want: "ccr.ccs.tencentyun.com/team/app"},
		{name: "空字符串", raw: "", wantErr: true},
		{name: "只有协议头", raw: "https://", wantErr: true},
		{name: "含空格", raw: "ccr.ccs.tencentyun.com/just soso", wantErr: true},
		{name: "中间空路径段", raw: "ccr.ccs.tencentyun.com//justsoso", wantErr: true},
		{name: "大写命名空间", raw: "ccr.ccs.tencentyun.com/JustSoso", wantErr: true},
		{name: "中文", raw: "镜像仓库/命名空间", wantErr: true},
		{name: "路径段首尾是分隔符", raw: "ccr.ccs.tencentyun.com/-justsoso", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeRegistry(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("normalizeRegistry(%q) = %q, 期望报错", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizeRegistry(%q) 返回意外错误: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("normalizeRegistry(%q) = %q, 期望 %q", tc.raw, got, tc.want)
			}
		})
	}
}

// splitImageRepository 必须与 formatImageName 对同一份 registry 有相同解释，
// 即 registry 已被归一化时不再需要自己去剥协议头。
func TestSplitImageRepository(t *testing.T) {
	host, repository := splitImageRepository("ccr.ccs.tencentyun.com/justsoso-test", "server-go")
	if host != "ccr.ccs.tencentyun.com" {
		t.Fatalf("host = %q, 期望 ccr.ccs.tencentyun.com", host)
	}
	if repository != "justsoso-test/server-go" {
		t.Fatalf("repository = %q, 期望 justsoso-test/server-go", repository)
	}

	// 未归一化的输入也应得到一致结果（兜底归一化）。
	host, repository = splitImageRepository("https://ccr.ccs.tencentyun.com/justsoso-test/", "server-go")
	if host != "ccr.ccs.tencentyun.com" || repository != "justsoso-test/server-go" {
		t.Fatalf("兜底归一化失败: host=%q repository=%q", host, repository)
	}
}
