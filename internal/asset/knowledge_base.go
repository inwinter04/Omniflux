package asset

import (
	"encoding/json"

	"github.com/google/uuid"
)

type KnowledgeChunking struct {
	Strategy      string `json:"strategy"`
	MaxTokens     int    `json:"max_tokens"`
	OverlapTokens int    `json:"overlap_tokens"`
}

type KnowledgeVectorStore struct {
	Type       string `json:"type"`
	Collection string `json:"collection"`
}

type KnowledgeSource struct {
	Type string `json:"type"`
	Ref  string `json:"ref"`
}

type KnowledgeBaseSpec struct {
	Description             string               `json:"description,omitempty"`
	Backend                 string               `json:"backend"`
	RetrievalURL            string               `json:"retrieval_url,omitempty"`
	EmbeddingModelServiceID string               `json:"embedding_model_service_id,omitempty"`
	RerankModelServiceID    string               `json:"rerank_model_service_id,omitempty"`
	Chunking                KnowledgeChunking    `json:"chunking"`
	VectorStore             KnowledgeVectorStore `json:"vector_store"`
	Sources                 []KnowledgeSource    `json:"sources"`
	Governance              GovernanceSpec       `json:"governance"`
}

func ParseKnowledgeBaseSpec(raw json.RawMessage) (KnowledgeBaseSpec, error) {
	var spec KnowledgeBaseSpec
	if err := decodeStrictConfig(raw, &spec); err != nil {
		return KnowledgeBaseSpec{}, err
	}
	if spec.Sources == nil {
		spec.Sources = []KnowledgeSource{}
	}
	if err := ValidateKnowledgeBaseSpec(spec); err != nil {
		return KnowledgeBaseSpec{}, err
	}
	return spec, nil
}

func ValidateKnowledgeBaseSpec(spec KnowledgeBaseSpec) error {
	if err := requireEnum("backend", spec.Backend, "external"); err != nil {
		return err
	}
	if spec.RetrievalURL != "" {
		if err := requireDataURL("retrieval_url", spec.RetrievalURL); err != nil {
			return err
		}
	}
	for field, value := range map[string]string{
		"embedding_model_service_id": spec.EmbeddingModelServiceID,
		"rerank_model_service_id":    spec.RerankModelServiceID,
	} {
		if value != "" {
			if _, err := uuid.Parse(value); err != nil {
				return configError(field, "asset-config-field-invalid")
			}
		}
	}
	if err := requireText("chunking.strategy", spec.Chunking.Strategy); err != nil {
		return err
	}
	if spec.Chunking.MaxTokens <= 0 || spec.Chunking.OverlapTokens < 0 || spec.Chunking.OverlapTokens >= spec.Chunking.MaxTokens {
		return configError("chunking", "asset-config-chunking-invalid")
	}
	if err := requireText("vector_store.type", spec.VectorStore.Type); err != nil {
		return err
	}
	if err := requireText("vector_store.collection", spec.VectorStore.Collection); err != nil {
		return err
	}
	for index, source := range spec.Sources {
		if err := requireText("sources.type", source.Type); err != nil {
			return configError(fieldIndex("sources", index, "type"), "asset-config-field-invalid")
		}
		if err := requireText("sources.ref", source.Ref); err != nil {
			return configError(fieldIndex("sources", index, "ref"), "asset-config-field-invalid")
		}
	}
	return validateGovernance("governance", spec.Governance)
}
