package define

// ResItem 一项资源变动。Type 取自下面的 ResType* 常量，Count 为变化量（正增负减）。
type ResItem struct {
	Type  int   `json:"type"`
	Id    int   `json:"id"`
	Count int64 `json:"count"`
}
