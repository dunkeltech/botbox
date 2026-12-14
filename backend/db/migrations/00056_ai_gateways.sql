-- SPDX-License-Identifier: AGPL-3.0-only

-- +goose Up
-- AI gateways (ADR-0064): a workspace LLM endpoint can also serve the
-- Anthropic Messages, OpenAI Responses and Gemini protocols, so Claude Code,
-- Codex and agy bots can route through it. base_url stays the OpenAI
-- Chat Completions base that Pi uses.
ALTER TABLE llm_endpoints
    ADD COLUMN anthropic_base_url VARCHAR(512)
        CHECK (anthropic_base_url IS NULL OR anthropic_base_url ~ '^https?://[^/?#@[:space:]]+(/[^?#[:space:]]*)?$'),
    ADD COLUMN gemini_base_url VARCHAR(512)
        CHECK (gemini_base_url IS NULL OR gemini_base_url ~ '^https?://[^/?#@[:space:]]+(/[^?#[:space:]]*)?$'),
    ADD COLUMN openai_responses BOOLEAN NOT NULL DEFAULT false,
    -- 'authorization' sends "Bearer <token>"; any other name carries the raw token.
    ADD COLUMN auth_header VARCHAR(64) NOT NULL DEFAULT 'authorization'
        CHECK (auth_header ~ '^[a-z0-9][a-z0-9-]{0,63}$'),
    ADD COLUMN token_expires_at TIMESTAMPTZ,
    -- Set when Claude subscriptions may go through the gateway: the
    -- subscription token keeps Authorization, so the gateway token travels
    -- in this header instead of auth_header. Gateways often take bearer
    -- tokens for API traffic and a dedicated header for subscriptions.
    ADD COLUMN anthropic_subscription_header VARCHAR(64)
        CHECK (anthropic_subscription_header IS NULL
            OR (anthropic_subscription_header ~ '^[a-z0-9][a-z0-9-]{0,63}$' AND anthropic_subscription_header <> 'authorization')),
    ADD CONSTRAINT llm_endpoints_anthropic_subscription_check
        CHECK (anthropic_subscription_header IS NULL OR anthropic_base_url IS NOT NULL);

-- Pi bots still need an endpoint. Claude Code, Codex and agy (API key) bots
-- may route through one; the remaining runners never do.
ALTER TABLE bots
    DROP CONSTRAINT bots_llm_endpoint_provider_check,
    ADD CONSTRAINT bots_llm_endpoint_provider_check CHECK (
        CASE
            WHEN llm_provider = 'openai-compatible' THEN llm_endpoint_id IS NOT NULL
            WHEN llm_provider IN ('anthropic', 'claude', 'openai', 'codex', 'google', 'agy') THEN true
            ELSE llm_endpoint_id IS NULL
        END
    );

