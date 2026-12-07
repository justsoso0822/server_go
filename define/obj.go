package define

// Obj 是任意 JSON 对象的简写，等价于 map[string]any。
// 用类型别名（带 =）而不是命名类型，因此可以和 map[string]any 直接互赋，
// 调用方（handler 等）不需要任何转换。
type Obj = map[string]any
