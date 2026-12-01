package dataplane

// 多模态接口沿用 OpenAI 入口命名,便于在用量报表中区分同一厂商下的不同协议。
const (
	ClientProtocolOpenAIRerank         = "openai_rerank"
	ClientProtocolOpenAISpeech         = "openai_speech"
	ClientProtocolOpenAITranscriptions = "openai_transcriptions"
	ClientProtocolOpenAIImages         = "openai_images"
	ClientProtocolOpenAIFiles          = "openai_files"
	ClientProtocolOpenAIBatches        = "openai_batches"
)
