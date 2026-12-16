package service

// ResellerUsage 只传递计价时确定的基础倍率和可展示的用量，不包含上游信息。
type ResellerUsage struct {
	GroupID                      *int64
	BaseRate                     float64
	Model                        string
	Images, Videos, VideoSeconds int
}

func newResellerUsage(l *UsageLog) *ResellerUsage {
	v := &ResellerUsage{GroupID: l.GroupID, BaseRate: l.BaseGroupRate, Model: l.RequestedModel, Images: l.ImageCount, Videos: l.VideoCount}
	if v.Model == "" {
		v.Model = l.Model
	}
	if l.VideoDurationSeconds != nil {
		v.VideoSeconds = *l.VideoDurationSeconds
	}
	return v
}
