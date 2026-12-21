#!/usr/bin/env python3
"""Offline multi-model Decisions API evaluation & benchmark script for ai-captcha-bot.

Loads the exact same prompts/decisions_prompt.json embedded into the Go binary,
reads AI provider credentials from environment variables, supports single-record
and batch JSON/JSONL datasets with ground-truth spam/crawling-bot labels, and
reports complete dimensional scores, deterministic policy verdicts, and accuracy
metrics.

Supports three platform-agnostic wire-protocol types:
  - gemini: Gemini Decisions 2 API (default https://generativelanguage.googleapis.com/v1beta/decisions)
  - openai: OpenAI Decisions API (default https://api.openai.com/v1/decisions)
  - jev:    TypeSafe System One / Jev 1.16+ API (default https://api.typesafe.ai/v1/systemone)

Core functionality uses the Python standard library only. Optional Pillow (`PIL`)
is used only when converting animated GIF avatars to compressed JPEG.
"""

from __future__ import annotations

import argparse
import base64
import concurrent.futures
from dataclasses import dataclass, field
import hashlib
import json
import math
import mimetypes
import os
from pathlib import Path
import re
import sys
import time
from typing import Any, Callable, Dict, List, Optional, Sequence, Tuple
import urllib.error
import urllib.request

PROMPT_SCHEMA_VERSION = 1
DEFAULT_MAX_AVATAR_BYTES = 2 * 1024 * 1024

DEFAULT_GEMINI_ENDPOINT = "https://generativelanguage.googleapis.com/v1beta/decisions"
DEFAULT_OPENAI_ENDPOINT = "https://api.openai.com/v1/decisions"
DEFAULT_JEV_ENDPOINT = "https://api.typesafe.ai/v1/systemone"
TYPESAFE_DANGER_ZONE_IMAGES_HEADER = "TypeSafe-Danger-Zone-Images"
DEFAULT_AVATAR_MAX_DIM = 640
DEFAULT_AVATAR_JPEG_QUALITY = 80

Q_SPAM_SCORE = "spam_score"
Q_CRAWLING_BOT_SCORE = "crawling_bot_score"
Q_LANGUAGE_MATCH_SCORE = "language_match_score"
Q_DETECTED_LANGUAGE = "detected_language"
Q_AUTHENTICITY_SCORE = "profile_authenticity_score"
Q_AVATAR_RISK = "avatar_risk"
Q_CUSTOM_RULES_VIOLATION = "custom_rules_violation_score"
Q_OVERALL_RISK = "overall_risk"

DEFAULT_CUSTOM_RULES_REJECT_THRESHOLD = 0.70

VERDICT_APPROVE = "approve"
VERDICT_BORDERLINE = "borderline"
VERDICT_REJECT = "reject"
VALID_VERDICTS = (VERDICT_APPROVE, VERDICT_BORDERLINE, VERDICT_REJECT)

# Ported from internal/domain/language.go
LANGUAGE_ALIASES: Dict[str, str] = {
    "zh": "zh",
    "zh-hans": "zh",
    "zh-hant": "zh",
    "zh-cn": "zh",
    "zh-tw": "zh",
    "zh-hk": "zh",
    "zh-sg": "zh",
    "cn": "zh",
    "chinese": "zh",
    "中文": "zh",
    "汉语": "zh",
    "en": "en",
    "en-us": "en",
    "en-gb": "en",
    "en-au": "en",
    "english": "en",
    "英文": "en",
    "英语": "en",
    "ja": "ja",
    "ja-jp": "ja",
    "jp": "ja",
    "japanese": "ja",
    "日语": "ja",
    "日文": "ja",
    "ko": "ko",
    "ko-kr": "ko",
    "kr": "ko",
    "korean": "ko",
    "韩语": "ko",
    "韩文": "ko",
    "ru": "ru",
    "ru-ru": "ru",
    "russian": "ru",
    "俄语": "ru",
    "俄文": "ru",
    "es": "es",
    "es-es": "es",
    "es-mx": "es",
    "spanish": "es",
    "西语": "es",
    "西班牙语": "es",
    "fr": "fr",
    "fr-fr": "fr",
    "french": "fr",
    "法语": "fr",
    "法文": "fr",
    "de": "de",
    "de-de": "de",
    "german": "de",
    "德语": "de",
    "德文": "de",
    "pt": "pt",
    "pt-br": "pt",
    "pt-pt": "pt",
    "portuguese": "pt",
    "葡语": "pt",
    "葡萄牙语": "pt",
    "ar": "ar",
    "arabic": "ar",
    "阿语": "ar",
    "阿拉伯语": "ar",
    "vi": "vi",
    "vn": "vi",
    "vietnamese": "vi",
    "越语": "vi",
    "越南语": "vi",
    "th": "th",
    "thai": "th",
    "泰语": "th",
    "uk": "uk",
    "ua": "uk",
    "ukrainian": "uk",
    "乌克兰语": "uk",
    "id": "id",
    "indonesian": "id",
    "印尼语": "id",
    "it": "it",
    "italian": "it",
    "意大利语": "it",
    "tr": "tr",
    "turkish": "tr",
    "土耳其语": "tr",
    "nl": "nl",
    "dutch": "nl",
    "荷兰语": "nl",
    "pl": "pl",
    "polish": "pl",
    "波兰语": "pl",
}

WRAPPER_KEYS = {"id", "note", "group_config", "profile", "expected"}
FLAT_LABEL_KEYS = {
    "id",
    "note",
    "group_config",
    "expected",
    "is_spam",
    "is_crawling_bot",
    "is_custom_rules_violation",
    "is_malicious",
    "verdict",
    "expected_verdict",
}

_IMAGE_EXTENSIONS = (".jpg", ".jpeg", ".png", ".webp", ".gif", ".bmp")

DEFAULT_PROMPTS_PATH = Path(__file__).resolve().parent.parent / "prompts" / "decisions_prompt.json"


# ---------------------------------------------------------------------------
# JSON & Math Helpers (Go parity)
# ---------------------------------------------------------------------------


def escape_html_json(text: str) -> str:
    """Match Go encoding/json HTML escaping to prevent XML tag breakout."""
    return text.replace("<", "\\u003c").replace(">", "\\u003e").replace("&", "\\u0026")


def dump_json_go_style(obj: Any) -> str:
    """Pretty JSON with 2-space indent and Go-style HTML escaping (<, >, &)."""
    return escape_html_json(json.dumps(obj, indent=2, ensure_ascii=False))


def dump_json_compact_go_style(obj: Any) -> str:
    return escape_html_json(json.dumps(obj, separators=(",", ":"), ensure_ascii=False))


def clamp01(value: float) -> float:
    if math.isnan(value):
        return 0.0
    if value < 0.0:
        return 0.0
    if value > 1.0:
        return 1.0
    return float(value)


def round2(value: float) -> float:
    """Match Go's math.Round(v*100)/100 (half away from zero for non-negative values)."""
    if value >= 0:
        return math.floor(value * 100.0 + 0.5) / 100.0
    return math.ceil(value * 100.0 - 0.5) / 100.0


def truncate_string(text: str, max_len: int = 500) -> str:
    if len(text) <= max_len:
        return text
    return text[:max_len] + "..."


def first_non_empty(*values: str) -> str:
    for val in values:
        if val:
            return val
    return ""


def first_non_zero(*values: int) -> int:
    for val in values:
        if val:
            return val
    return 0


def coerce_bool(val: Any, field_name: str = "value") -> Optional[bool]:
    if val is None:
        return None
    if isinstance(val, bool):
        return val
    if isinstance(val, int) and val in (0, 1):
        return bool(val)
    if isinstance(val, str):
        low = val.strip().lower()
        if low in ("true", "1", "yes", "y"):
            return True
        if low in ("false", "0", "no", "n"):
            return False
    raise ValueError(f"invalid boolean for {field_name}: {val!r}")


# ---------------------------------------------------------------------------
# Language Normalization (ported from internal/domain/language.go)
# ---------------------------------------------------------------------------


def _is_ascii_letters(s: str) -> bool:
    return bool(s) and all("a" <= ch <= "z" for ch in s)


def _is_valid_lang_code(s: str) -> bool:
    if len(s) < 2 or len(s) > 8:
        return False
    if s[0] == "-" or s[-1] == "-":
        return False
    return all(("a" <= ch <= "z") or ("0" <= ch <= "9") or ch == "-" for ch in s)


def normalize_language_code(raw: Optional[str]) -> str:
    if not raw:
        return ""
    s = str(raw).strip().lower().replace("_", "-")
    if not s:
        return ""
    if s in LANGUAGE_ALIASES:
        return LANGUAGE_ALIASES[s]
    if "-" in s:
        base = s.split("-", 1)[0]
        if base in LANGUAGE_ALIASES:
            return LANGUAGE_ALIASES[base]
        if _is_ascii_letters(base) and 2 <= len(base) <= 3:
            return base
    if _is_valid_lang_code(s):
        return s
    return ""


def normalize_languages(langs: Optional[Sequence[str]]) -> List[str]:
    if not langs:
        return []
    seen = set()
    out: List[str] = []
    for raw in langs:
        code = normalize_language_code(raw)
        if not code or code in seen:
            continue
        seen.add(code)
        out.append(code)
    out.sort()
    return out


def parse_language_input(raw: str) -> List[str]:
    parts = re.split(r"[,，;；/|\s]+", raw.strip())
    return normalize_languages([p for p in parts if p])


def has_allowed_language(allowed: Sequence[str], code: str) -> bool:
    norm = normalize_language_code(code)
    if not norm:
        return False
    return any(normalize_language_code(item) == norm for item in allowed)


# ---------------------------------------------------------------------------
# Prompt Config Loader & Validator (parity with internal/evaluator/prompt_config.go)
# ---------------------------------------------------------------------------


@dataclass
class InputTemplate:
    system_preamble: str
    custom_rules_priority_note: str
    group_context_tag: str
    user_profile_tag: str
    avatar_attached_note: str


@dataclass
class LanguageDescriptions:
    common: Dict[str, str]
    extra: Dict[str, str]
    fallback_template: str


@dataclass
class QuestionTemplate:
    type: str
    instructions: str
    score_criteria: List[str] = field(default_factory=list)
    choice_criteria: Dict[str, str] = field(default_factory=dict)


@dataclass
class PromptConfig:
    schema_version: int
    description: str
    input_template: InputTemplate
    language_descriptions: LanguageDescriptions
    questions: Dict[str, QuestionTemplate]
    fingerprint: str

    def language_prompt_desc(self, code: str) -> str:
        norm = normalize_language_code(code)
        if norm:
            if norm in self.language_descriptions.common:
                return self.language_descriptions.common[norm]
            if norm in self.language_descriptions.extra:
                return self.language_descriptions.extra[norm]
            code = norm
        return self.language_descriptions.fallback_template.replace("{{code}}", code)


def _parse_prompt_text(val: Any, field_name: str) -> str:
    if val is None:
        return ""
    if isinstance(val, str):
        return val
    if isinstance(val, list) and all(isinstance(item, str) for item in val):
        return "\n".join(val)
    raise ValueError(f"{field_name} must be a JSON string or array of strings")


def _validate_tag_name(field_name: str, tag: str) -> None:
    if not tag:
        raise ValueError(f"{field_name} is required")
    if "<" in tag or ">" in tag:
        raise ValueError(f"{field_name} {tag!r} must not contain '<' or '>'")
    if any(ch.isspace() for ch in tag):
        raise ValueError(f"{field_name} {tag!r} must not contain whitespace")


def _compute_prompt_fingerprint(cfg: PromptConfig) -> str:
    questions_canonical: Dict[str, Dict[str, Any]] = {}
    for key in sorted(cfg.questions.keys()):
        q = cfg.questions[key]
        entry: Dict[str, Any] = {
            "type": q.type,
            "instructions": q.instructions,
        }
        if q.score_criteria:
            entry["score_criteria"] = q.score_criteria
        if q.choice_criteria:
            entry["choice_criteria"] = dict(sorted(q.choice_criteria.items()))
        questions_canonical[key] = entry

    lang_desc: Dict[str, Any] = {
        "common": dict(sorted(cfg.language_descriptions.common.items())),
    }
    if cfg.language_descriptions.extra:
        lang_desc["extra"] = dict(sorted(cfg.language_descriptions.extra.items()))
    lang_desc["fallback_template"] = cfg.language_descriptions.fallback_template

    canonical = {
        "schema_version": cfg.schema_version,
        "input_template": {
            "system_preamble": cfg.input_template.system_preamble,
            "custom_rules_priority_note": cfg.input_template.custom_rules_priority_note,
            "group_context_tag": cfg.input_template.group_context_tag,
            "user_profile_tag": cfg.input_template.user_profile_tag,
            "avatar_attached_note": cfg.input_template.avatar_attached_note,
        },
        "language_descriptions": lang_desc,
        "questions": questions_canonical,
    }
    raw = dump_json_compact_go_style(canonical).encode("utf-8")
    return hashlib.sha256(raw).hexdigest()


def parse_prompt_config(raw: Any) -> PromptConfig:
    if not isinstance(raw, dict):
        raise ValueError("prompt config must be a JSON object")

    schema_version = raw.get("schema_version")
    if not isinstance(schema_version, int) or schema_version != PROMPT_SCHEMA_VERSION:
        raise ValueError(f"unsupported prompt schema_version {schema_version!r} (expected {PROMPT_SCHEMA_VERSION})")

    raw_tmpl = raw.get("input_template")
    if not isinstance(raw_tmpl, dict):
        raise ValueError("input_template must be an object")

    input_template = InputTemplate(
        system_preamble=_parse_prompt_text(raw_tmpl.get("system_preamble"), "input_template.system_preamble"),
        custom_rules_priority_note=_parse_prompt_text(
            raw_tmpl.get("custom_rules_priority_note"), "input_template.custom_rules_priority_note"
        ),
        group_context_tag=str(raw_tmpl.get("group_context_tag", "")),
        user_profile_tag=str(raw_tmpl.get("user_profile_tag", "")),
        avatar_attached_note=str(raw_tmpl.get("avatar_attached_note", "")),
    )
    if not input_template.system_preamble.strip():
        raise ValueError("input_template.system_preamble is required")
    if not input_template.custom_rules_priority_note.strip():
        raise ValueError("input_template.custom_rules_priority_note is required")
    _validate_tag_name("input_template.group_context_tag", input_template.group_context_tag)
    _validate_tag_name("input_template.user_profile_tag", input_template.user_profile_tag)
    if not input_template.avatar_attached_note.strip():
        raise ValueError("input_template.avatar_attached_note is required")

    raw_langs = raw.get("language_descriptions")
    if not isinstance(raw_langs, dict):
        raise ValueError("language_descriptions must be an object")
    common_raw = raw_langs.get("common")
    if not isinstance(common_raw, dict) or not common_raw:
        raise ValueError("language_descriptions.common must be a non-empty object")
    common: Dict[str, str] = {}
    for k, v in common_raw.items():
        if not isinstance(k, str) or not isinstance(v, str) or not k.strip() or not v.strip():
            raise ValueError(f"language_descriptions.common contains empty key or value ({k!r}: {v!r})")
        common[k] = v

    extra_raw = raw_langs.get("extra") or {}
    if not isinstance(extra_raw, dict):
        raise ValueError("language_descriptions.extra must be an object")
    extra: Dict[str, str] = {}
    for k, v in extra_raw.items():
        if not isinstance(k, str) or not isinstance(v, str) or not k.strip() or not v.strip():
            raise ValueError(f"language_descriptions.extra contains empty key or value ({k!r}: {v!r})")
        extra[k] = v

    fallback_template = str(raw_langs.get("fallback_template", ""))
    if "{{code}}" not in fallback_template:
        raise ValueError("language_descriptions.fallback_template must contain {{code}}")

    raw_questions = raw.get("questions")
    if not isinstance(raw_questions, dict):
        raise ValueError("questions must be an object")

    questions: Dict[str, QuestionTemplate] = {}
    for key, qraw in raw_questions.items():
        if not isinstance(qraw, dict):
            raise ValueError(f"question {key!r} must be an object")
        qtype = str(qraw.get("type", ""))
        instructions = _parse_prompt_text(qraw.get("instructions"), f"questions.{key}.instructions")
        criteria_raw = qraw.get("criteria")

        score_criteria: List[str] = []
        choice_criteria: Dict[str, str] = {}
        if qtype == "score":
            if not isinstance(criteria_raw, list) or not all(isinstance(x, str) for x in criteria_raw):
                raise ValueError(f"question {key!r}: score criteria must be an array of strings")
            score_criteria = list(criteria_raw)
        elif qtype == "choice":
            if not isinstance(criteria_raw, dict) or not all(
                isinstance(ck, str) and isinstance(cv, str) for ck, cv in criteria_raw.items()
            ):
                raise ValueError(f"question {key!r}: choice criteria must be an object mapping key to description")
            choice_criteria = dict(criteria_raw)
        elif qtype == "noul":
            if criteria_raw not in (None, {}, []):
                raise ValueError(f"question {key!r}: noul question must not define criteria")
        else:
            raise ValueError(f"question {key!r}: unsupported type {qtype!r}")

        questions[key] = QuestionTemplate(
            type=qtype,
            instructions=instructions,
            score_criteria=score_criteria,
            choice_criteria=choice_criteria,
        )

    required_specs: List[Tuple[str, str, int, Tuple[str, ...], str]] = [
        (Q_SPAM_SCORE, "score", 2, (), ""),
        (Q_CRAWLING_BOT_SCORE, "score", 2, (), ""),
        (Q_LANGUAGE_MATCH_SCORE, "score", 2, (), "{{allowed_languages}}"),
        (Q_DETECTED_LANGUAGE, "choice", 0, ("other", "unknown"), ""),
        (Q_AUTHENTICITY_SCORE, "score", 2, (), ""),
        (Q_AVATAR_RISK, "noul", 0, (), ""),
        (Q_CUSTOM_RULES_VIOLATION, "score", 2, (), "{{custom_rules}}"),
        (Q_OVERALL_RISK, "choice", 0, ("safe", "suspicious", "high_risk"), ""),
    ]
    for key, expected_type, min_levels, required_choices, must_contain in required_specs:
        if key not in questions:
            raise ValueError(f"missing required question {key!r}")
        q = questions[key]
        if q.type != expected_type:
            raise ValueError(f"question {key!r}: expected type {expected_type!r}, got {q.type!r}")
        if not q.instructions.strip():
            raise ValueError(f"question {key!r}: instructions must not be empty")
        if must_contain and must_contain not in q.instructions:
            raise ValueError(f"question {key!r}: instructions must contain {must_contain}")
        if expected_type == "score":
            if len(q.score_criteria) < min_levels:
                raise ValueError(f"question {key!r}: score criteria must have at least {min_levels} items")
            for idx, item in enumerate(q.score_criteria):
                if not item.strip():
                    raise ValueError(f"question {key!r}: score criteria[{idx}] must not be empty")
        if expected_type == "choice":
            for ck, cv in q.choice_criteria.items():
                if not ck.strip() or not cv.strip():
                    raise ValueError(f"question {key!r}: choice criteria contains empty key or value ({ck!r}: {cv!r})")
            for needed in required_choices:
                if not q.choice_criteria.get(needed, "").strip():
                    raise ValueError(f"question {key!r}: choice criteria missing required key {needed!r}")

    cfg = PromptConfig(
        schema_version=schema_version,
        description=str(raw.get("description", "")),
        input_template=input_template,
        language_descriptions=LanguageDescriptions(
            common=common,
            extra=extra,
            fallback_template=fallback_template,
        ),
        questions=questions,
        fingerprint="",
    )
    cfg.fingerprint = _compute_prompt_fingerprint(cfg)
    return cfg


def load_prompt_config(path: Path) -> PromptConfig:
    try:
        raw_text = path.read_text(encoding="utf-8")
    except OSError as exc:
        raise ValueError(f"read prompt config {path}: {exc}") from exc
    try:
        data = json.loads(raw_text)
    except json.JSONDecodeError as exc:
        raise ValueError(f"parse prompt config {path}: {exc}") from exc
    return parse_prompt_config(data)


# ---------------------------------------------------------------------------
# Group Config & Policy Engine (parity with internal/domain/group.go & evaluator.go)
# ---------------------------------------------------------------------------


@dataclass
class GroupConfig:
    enable_spam: bool = True
    enable_crawling_bot: bool = True
    enable_language: bool = True
    enable_authenticity: bool = True
    enable_avatar_image: bool = True

    weight_spam: float = 0.45
    weight_crawling_bot: float = 0.35
    weight_language: float = 0.10
    weight_authenticity: float = 0.10

    spam_reject_threshold: float = 0.75
    crawling_bot_reject_threshold: float = 0.75
    language_mismatch_threshold: float = 0.85
    custom_rules_reject_threshold: float = DEFAULT_CUSTOM_RULES_REJECT_THRESHOLD
    composite_reject_threshold: float = 0.70
    borderline_threshold: float = 0.45

    allowed_languages: List[str] = field(default_factory=list)
    chat_title: str = ""
    group_description: str = ""
    custom_rules: str = ""

    def apply_preset(self, preset: str) -> None:
        key = preset.strip().lower()
        if key == "relaxed":
            self.spam_reject_threshold = 0.85
            self.crawling_bot_reject_threshold = 0.85
            self.language_mismatch_threshold = 0.92
            self.custom_rules_reject_threshold = 0.80
            self.composite_reject_threshold = 0.80
            self.borderline_threshold = 0.60
        elif key == "balanced":
            self.spam_reject_threshold = 0.75
            self.crawling_bot_reject_threshold = 0.75
            self.language_mismatch_threshold = 0.85
            self.custom_rules_reject_threshold = 0.70
            self.composite_reject_threshold = 0.70
            self.borderline_threshold = 0.45
        elif key == "strict":
            self.spam_reject_threshold = 0.60
            self.crawling_bot_reject_threshold = 0.60
            self.language_mismatch_threshold = 0.75
            self.custom_rules_reject_threshold = 0.55
            self.composite_reject_threshold = 0.55
            self.borderline_threshold = 0.35
        else:
            raise ValueError(f"unknown preset {preset!r} (expected relaxed, balanced, or strict)")

    def clone(self) -> "GroupConfig":
        return GroupConfig(
            enable_spam=self.enable_spam,
            enable_crawling_bot=self.enable_crawling_bot,
            enable_language=self.enable_language,
            enable_authenticity=self.enable_authenticity,
            enable_avatar_image=self.enable_avatar_image,
            weight_spam=self.weight_spam,
            weight_crawling_bot=self.weight_crawling_bot,
            weight_language=self.weight_language,
            weight_authenticity=self.weight_authenticity,
            spam_reject_threshold=self.spam_reject_threshold,
            crawling_bot_reject_threshold=self.crawling_bot_reject_threshold,
            language_mismatch_threshold=self.language_mismatch_threshold,
            custom_rules_reject_threshold=self.custom_rules_reject_threshold,
            composite_reject_threshold=self.composite_reject_threshold,
            borderline_threshold=self.borderline_threshold,
            allowed_languages=list(self.allowed_languages),
            chat_title=self.chat_title,
            group_description=self.group_description,
            custom_rules=self.custom_rules,
        )

    def apply_overrides(self, data: Optional[Dict[str, Any]]) -> None:
        if not data:
            return
        if "preset" in data and data["preset"]:
            self.apply_preset(str(data["preset"]))
        for bool_field in (
            "enable_spam",
            "enable_crawling_bot",
            "enable_language",
            "enable_authenticity",
            "enable_avatar_image",
        ):
            if bool_field in data and data[bool_field] is not None:
                setattr(self, bool_field, bool(data[bool_field]))
        for float_field in (
            "weight_spam",
            "weight_crawling_bot",
            "weight_language",
            "weight_authenticity",
            "spam_reject_threshold",
            "crawling_bot_reject_threshold",
            "language_mismatch_threshold",
            "custom_rules_reject_threshold",
            "composite_reject_threshold",
            "borderline_threshold",
        ):
            if float_field in data and data[float_field] is not None:
                setattr(self, float_field, float(data[float_field]))
        if "allowed_languages" in data and data["allowed_languages"] is not None:
            langs = data["allowed_languages"]
            if isinstance(langs, str):
                self.allowed_languages = parse_language_input(langs)
            elif isinstance(langs, list):
                self.allowed_languages = normalize_languages([str(x) for x in langs])
            else:
                raise ValueError(f"allowed_languages must be list or comma-separated string, got {type(langs).__name__}")
        for str_field in ("chat_title", "group_description", "custom_rules"):
            if str_field in data and data[str_field] is not None:
                setattr(self, str_field, str(data[str_field]))

    def to_dict(self) -> Dict[str, Any]:
        return {
            "enable_spam": self.enable_spam,
            "enable_crawling_bot": self.enable_crawling_bot,
            "enable_language": self.enable_language,
            "enable_authenticity": self.enable_authenticity,
            "enable_avatar_image": self.enable_avatar_image,
            "weight_spam": self.weight_spam,
            "weight_crawling_bot": self.weight_crawling_bot,
            "weight_language": self.weight_language,
            "weight_authenticity": self.weight_authenticity,
            "spam_reject_threshold": self.spam_reject_threshold,
            "crawling_bot_reject_threshold": self.crawling_bot_reject_threshold,
            "language_mismatch_threshold": self.language_mismatch_threshold,
            "custom_rules_reject_threshold": self.custom_rules_reject_threshold,
            "composite_reject_threshold": self.composite_reject_threshold,
            "borderline_threshold": self.borderline_threshold,
            "allowed_languages": normalize_languages(self.allowed_languages),
            "chat_title": self.chat_title,
            "group_description": self.group_description,
            "custom_rules": self.custom_rules,
        }


# ---------------------------------------------------------------------------
# Decision Request / Response Models & Avatar Handling
# ---------------------------------------------------------------------------


@dataclass
class InputPart:
    kind: str  # "text" | "image"
    text: str = ""
    mime_type: str = ""
    data: bytes = b""


@dataclass
class QuestionSpec:
    type: str  # "score" | "choice" | "noul"
    instructions: str
    score_criteria: Optional[List[str]] = None
    choice_criteria: Optional[Dict[str, str]] = None


@dataclass
class DecisionRequest:
    model: str
    input_parts: List[InputPart]
    questions: Dict[str, QuestionSpec]


@dataclass
class Answer:
    type: str
    noul: Optional[float] = None
    choice: str = ""
    score: Optional[float] = None
    confidence: float = 0.0
    probabilities: Dict[str, float] = field(default_factory=dict)
    legend: Dict[str, str] = field(default_factory=dict)


@dataclass
class Usage:
    input_tokens: int = 0
    output_tokens: int = 0
    total_tokens: int = 0


@dataclass
class DecisionResponse:
    model: str
    answers: Dict[str, Answer]
    usage: Usage
    latency_ms: int


@dataclass
class DimensionScore:
    enabled: bool = False
    score: float = 0.0
    raw_score: float = 0.0
    confidence: float = 0.0
    probabilities: Dict[str, float] = field(default_factory=dict)

    def to_dict(self) -> Dict[str, Any]:
        out: Dict[str, Any] = {
            "enabled": self.enabled,
            "score": self.score,
            "raw_score": self.raw_score,
            "confidence": self.confidence,
        }
        if self.probabilities:
            out["probabilities"] = self.probabilities
        return out


@dataclass
class EvaluationResult:
    spam: DimensionScore = field(default_factory=DimensionScore)
    crawling_bot: DimensionScore = field(default_factory=DimensionScore)
    language_match: DimensionScore = field(default_factory=DimensionScore)
    detected_language: str = ""
    detected_language_confidence: float = 0.0
    detected_language_probabilities: Dict[str, float] = field(default_factory=dict)
    profile_authenticity: DimensionScore = field(default_factory=DimensionScore)
    avatar_risk: Optional[DimensionScore] = None
    custom_rules_violation: Optional[DimensionScore] = None

    overall_risk_choice: str = ""
    overall_risk_confidence: float = 0.0

    composite_risk: float = 0.0
    verdict: str = ""
    reasons: List[str] = field(default_factory=list)

    provider_name: str = ""
    provider_type: str = ""
    model: str = ""
    input_tokens: int = 0
    output_tokens: int = 0
    latency_ms: int = 0

    def to_dict(self) -> Dict[str, Any]:
        out: Dict[str, Any] = {
            "spam": self.spam.to_dict(),
            "crawling_bot": self.crawling_bot.to_dict(),
            "language_match": self.language_match.to_dict(),
            "detected_language": self.detected_language,
            "detected_language_confidence": self.detected_language_confidence,
            "profile_authenticity": self.profile_authenticity.to_dict(),
            "overall_risk_choice": self.overall_risk_choice,
            "overall_risk_confidence": self.overall_risk_confidence,
            "composite_risk": self.composite_risk,
            "verdict": self.verdict,
            "reasons": self.reasons,
            "provider_name": self.provider_name,
            "provider_type": self.provider_type,
            "model": self.model,
            "input_tokens": self.input_tokens,
            "output_tokens": self.output_tokens,
            "latency_ms": self.latency_ms,
        }
        if self.detected_language_probabilities:
            out["detected_language_probabilities"] = self.detected_language_probabilities
        if self.avatar_risk is not None:
            out["avatar_risk"] = self.avatar_risk.to_dict()
        if self.custom_rules_violation is not None:
            out["custom_rules_violation"] = self.custom_rules_violation.to_dict()
        return out


def _detect_image_mime(data: bytes, filename: Optional[str] = None, explicit_mime: str = "") -> str:
    if explicit_mime.strip():
        return explicit_mime.strip()
    if data.startswith(b"\xff\xd8\xff"):
        return "image/jpeg"
    if data.startswith(b"\x89PNG\r\n\x1a\n"):
        return "image/png"
    if data.startswith(b"GIF87a") or data.startswith(b"GIF89a"):
        return "image/gif"
    if len(data) >= 12 and data[:4] == b"RIFF" and data[8:12] == b"WEBP":
        return "image/webp"
    if filename:
        guessed, _ = mimetypes.guess_type(filename)
        if guessed and guessed.startswith("image/"):
            return guessed
    return "image/jpeg"


def _looks_like_file_path(value: str) -> bool:
    if "\n" in value or "\r" in value:
        return False
    return "/" in value or "\\" in value or value.lower().endswith(_IMAGE_EXTENSIONS)


def _has_image_magic(data: bytes) -> bool:
    return (
        data.startswith(b"\xff\xd8\xff")
        or data.startswith(b"\x89PNG\r\n\x1a\n")
        or data.startswith(b"GIF87a")
        or data.startswith(b"GIF89a")
        or (len(data) >= 12 and data[:4] == b"RIFF" and data[8:12] == b"WEBP")
        or data.startswith(b"BM")
    )


def _find_avatar_file(raw_path: str, base_dir: Optional[Path]) -> Optional[Path]:
    candidate = Path(raw_path)
    if candidate.is_absolute():
        return candidate if candidate.exists() else None
    if base_dir is not None and (base_dir / candidate).exists():
        return base_dir / candidate
    if candidate.exists():
        return candidate
    return None


def _decode_base64_avatar(
    raw_b64: str,
    explicit_mime: str = "",
    max_avatar_bytes: int = DEFAULT_MAX_AVATAR_BYTES,
    error_label: str = "avatar_base64",
) -> Optional[Tuple[bytes, str]]:
    b64_payload = raw_b64.strip()
    if not b64_payload:
        return None
    if b64_payload.startswith("data:") and "," in b64_payload:
        header, b64_payload = b64_payload.split(",", 1)
        if not explicit_mime and ";" in header:
            explicit_mime = header[5:].split(";", 1)[0]
    compact = re.sub(r"\s+", "", b64_payload)
    if not compact:
        return None
    try:
        data = base64.b64decode(compact, validate=True)
    except Exception as exc:
        raise ValueError(f"invalid {error_label}: {exc}") from exc
    if len(data) > max_avatar_bytes:
        raise ValueError(f"avatar exceeds max size limit ({max_avatar_bytes} bytes)")
    if not data:
        return None
    return data, _detect_image_mime(data, explicit_mime=explicit_mime)


def _load_avatar_file(
    raw_path: str,
    base_dir: Optional[Path],
    explicit_mime: str = "",
    max_avatar_bytes: int = DEFAULT_MAX_AVATAR_BYTES,
) -> Optional[Tuple[bytes, str]]:
    candidate = _find_avatar_file(raw_path, base_dir)
    if candidate is None:
        raise ValueError(f"avatar file not found: {raw_path}")
    size = candidate.stat().st_size
    if size > max_avatar_bytes:
        raise ValueError(f"avatar exceeds max size limit ({max_avatar_bytes} bytes): {candidate}")
    data = candidate.read_bytes()
    if not data:
        return None
    return data, _detect_image_mime(data, filename=candidate.name, explicit_mime=explicit_mime)


def _resolve_avatar(
    profile: Dict[str, Any],
    base_dir: Optional[Path],
    max_avatar_bytes: int = DEFAULT_MAX_AVATAR_BYTES,
) -> Optional[Tuple[bytes, str]]:
    raw_path: Optional[str] = None
    raw_b64: Optional[str] = None
    explicit_mime = str(profile.get("avatar_mime_type") or "")

    avatar_obj = profile.get("avatar")
    if isinstance(avatar_obj, str):
        stripped = avatar_obj.strip()
        if stripped:
            if stripped.startswith("data:") and "," in stripped:
                return _decode_base64_avatar(stripped, explicit_mime=explicit_mime, max_avatar_bytes=max_avatar_bytes, error_label="avatar")
            existing = _find_avatar_file(stripped, base_dir)
            if existing is not None:
                return _load_avatar_file(stripped, base_dir=base_dir, explicit_mime=explicit_mime, max_avatar_bytes=max_avatar_bytes)
            # Try base64 before reporting a missing file path because standard base64 may contain '/'.
            try:
                decoded = _decode_base64_avatar(stripped, explicit_mime=explicit_mime, max_avatar_bytes=max_avatar_bytes, error_label="avatar")
            except ValueError as exc:
                if "exceeds max size limit" in str(exc):
                    raise
                decoded = None
            if decoded is not None and (not _looks_like_file_path(stripped) or _has_image_magic(decoded[0])):
                return decoded
            if _looks_like_file_path(stripped):
                raise ValueError(f"avatar file not found: {stripped}")
            raise ValueError("invalid avatar: neither an existing file path nor valid base64")
    elif isinstance(avatar_obj, dict):
        path_val = avatar_obj.get("path") or avatar_obj.get("file_path")
        if path_val is not None and str(path_val).strip():
            raw_path = str(path_val).strip()
        b64_val = avatar_obj.get("base64")
        if b64_val is not None and str(b64_val).strip():
            raw_b64 = str(b64_val).strip()
        if avatar_obj.get("mime_type"):
            explicit_mime = str(avatar_obj["mime_type"])
    elif avatar_obj is not None:
        raise ValueError(f"avatar must be a string, object, or null, got {type(avatar_obj).__name__}")

    if not raw_path and profile.get("avatar_path") is not None:
        val = str(profile["avatar_path"]).strip()
        if val:
            raw_path = val
    if not raw_b64 and profile.get("avatar_base64") is not None:
        val = str(profile["avatar_base64"]).strip()
        if val:
            raw_b64 = val

    if raw_b64:
        return _decode_base64_avatar(raw_b64, explicit_mime=explicit_mime, max_avatar_bytes=max_avatar_bytes, error_label="avatar_base64")

    if raw_path:
        return _load_avatar_file(raw_path, base_dir=base_dir, explicit_mime=explicit_mime, max_avatar_bytes=max_avatar_bytes)

    return None


def _sanitize_profile_for_report(profile: Dict[str, Any], base_dir: Optional[Path] = None) -> Dict[str, Any]:
    """Copy profile for report output while redacting inline base64 image payloads."""
    out = dict(profile)
    if isinstance(out.get("avatar_base64"), str) and out["avatar_base64"].strip():
        out["avatar_base64"] = f"<base64 omitted: {len(out['avatar_base64'])} chars>"
    avatar_obj = out.get("avatar")
    if isinstance(avatar_obj, dict):
        av_copy = dict(avatar_obj)
        if isinstance(av_copy.get("base64"), str) and av_copy["base64"].strip():
            av_copy["base64"] = f"<base64 omitted: {len(av_copy['base64'])} chars>"
        out["avatar"] = av_copy
    elif isinstance(avatar_obj, str):
        raw_av = avatar_obj.strip()
        if raw_av:
            if raw_av.startswith("data:") and "," in raw_av:
                out["avatar"] = f"<base64 omitted: {len(avatar_obj)} chars>"
            elif _find_avatar_file(raw_av, base_dir) is None:
                try:
                    decoded = _decode_base64_avatar(raw_av, error_label="avatar")
                except ValueError:
                    decoded = None
                if (decoded is not None and (not _looks_like_file_path(raw_av) or _has_image_magic(decoded[0]))) or not _looks_like_file_path(raw_av):
                    out["avatar"] = f"<base64 omitted: {len(avatar_obj)} chars>"
    return out


def _build_group_context_payload(group_cfg: GroupConfig, profile: Dict[str, Any]) -> Tuple[Dict[str, Any], List[str]]:
    chat_title = str(group_cfg.chat_title or profile.get("chat_title") or "").strip()
    chat_desc = first_non_empty(
        str(group_cfg.group_description or "").strip(),
        str(profile.get("chat_description") or "").strip(),
    )
    allowed_langs = normalize_languages(group_cfg.allowed_languages)
    custom_rules = str(group_cfg.custom_rules or "").strip()

    payload: Dict[str, Any] = {}
    if chat_title:
        payload["chat_title"] = chat_title
    if chat_desc:
        payload["chat_description"] = chat_desc
    if allowed_langs:
        payload["allowed_languages"] = allowed_langs
    if custom_rules:
        payload["custom_rules"] = custom_rules
    return payload, allowed_langs


def _build_untrusted_profile_payload(
    profile: Dict[str, Any],
    has_avatar: bool,
    avatar_mime: str,
) -> Dict[str, Any]:
    user_id = int(profile.get("user_id", 0) or 0)
    first_name = str(profile.get("first_name", "") or "")
    last_name = str(profile.get("last_name", "") or "")
    username = str(profile.get("username", "") or "")
    language_code = str(profile.get("language_code", "") or "")
    bio = str(profile.get("bio", "") or "")
    active_usernames = profile.get("active_usernames") or []
    birthdate = str(profile.get("birthdate", "") or "")
    personal_chat = profile.get("personal_chat")
    business_intro = profile.get("business_intro")
    accent_color_id = profile.get("accent_color_id")
    profile_accent_color_id = profile.get("profile_accent_color_id")
    invite_link = profile.get("invite_link")
    raw_ppc = profile.get("profile_photo_count")
    if raw_ppc is None:
        profile_photo_count = 1 if has_avatar else 0
    else:
        profile_photo_count = int(raw_ppc)
    first_profile_audio_title = str(profile.get("first_profile_audio_title", "") or "")
    profile_audio_count = int(profile.get("profile_audio_count", 0) or 0)
    if profile_audio_count == 0 and first_profile_audio_title.strip():
        profile_audio_count = 1
    profile_gift_count = int(profile.get("profile_gift_count", 0) or 0)
    join_source = str(profile.get("join_source", "") or "benchmark")

    # Preserve Go struct JSON field order & omitempty semantics.
    u: Dict[str, Any] = {
        "user_id": user_id,
        "account_id_digits": len(str(user_id)),
        "is_bot": bool(profile.get("is_bot", False)),
        "first_name": first_name,
    }
    if last_name:
        u["last_name"] = last_name
    if username:
        u["username"] = username
    u["has_username"] = bool(username.strip())
    if language_code:
        u["language_code"] = language_code
    u["is_premium"] = bool(profile.get("is_premium", False))
    u["added_to_attachment_menu"] = bool(profile.get("added_to_attachment_menu", False))
    if bio:
        u["bio"] = bio
    u["has_bio"] = bool(bio.strip())
    if active_usernames:
        u["active_usernames"] = list(active_usernames)
    if birthdate:
        u["birthdate"] = birthdate
    if personal_chat is not None:
        u["personal_chat"] = personal_chat
    u["has_personal_chat"] = personal_chat is not None
    if business_intro is not None:
        u["business_intro"] = business_intro
    u["has_business_intro"] = business_intro is not None
    u["has_emoji_status"] = bool(profile.get("has_emoji_status", False))
    if accent_color_id is not None:
        u["accent_color_id"] = int(accent_color_id)
    if profile_accent_color_id is not None:
        u["profile_accent_color_id"] = int(profile_accent_color_id)
    u["has_private_forwards"] = bool(profile.get("has_private_forwards", False))
    u["has_restricted_voice_and_video"] = bool(profile.get("has_restricted_voice_and_video", False))
    if invite_link is not None:
        u["invite_link"] = invite_link
    u["profile_photo_count"] = profile_photo_count
    u["has_avatar_image"] = has_avatar
    if has_avatar and avatar_mime:
        u["avatar_mime_type"] = avatar_mime
    u["profile_audio_count"] = profile_audio_count
    if first_profile_audio_title:
        u["first_profile_audio_title"] = first_profile_audio_title
    u["profile_gift_count"] = profile_gift_count
    u["join_source"] = join_source
    return u


def build_decision_request(
    prompt_cfg: PromptConfig,
    group_cfg: GroupConfig,
    profile: Dict[str, Any],
    model: str,
    base_dir: Optional[Path] = None,
    max_avatar_bytes: int = DEFAULT_MAX_AVATAR_BYTES,
) -> DecisionRequest:
    g_ctx, allowed_langs = _build_group_context_payload(group_cfg, profile)
    g_ctx_json = dump_json_go_style(g_ctx)

    avatar_info: Optional[Tuple[bytes, str]] = None
    if group_cfg.enable_avatar_image:
        avatar_info = _resolve_avatar(profile, base_dir=base_dir, max_avatar_bytes=max_avatar_bytes)
    has_avatar = avatar_info is not None
    avatar_bytes = avatar_info[0] if avatar_info else b""
    avatar_mime = avatar_info[1] if avatar_info else ""

    u_payload = _build_untrusted_profile_payload(profile, has_avatar=has_avatar, avatar_mime=avatar_mime)
    u_json = dump_json_go_style(u_payload)

    group_tag = prompt_cfg.input_template.group_context_tag
    profile_tag = prompt_cfg.input_template.user_profile_tag
    custom_rules = str(g_ctx.get("custom_rules") or "")
    priority_section = f"\n\n{prompt_cfg.input_template.custom_rules_priority_note}" if custom_rules else ""
    text = (
        f"{prompt_cfg.input_template.system_preamble}\n\n"
        f"<{group_tag}>\n{g_ctx_json}\n</{group_tag}>"
        f"{priority_section}\n\n"
        f"<{profile_tag}>\n{u_json}\n</{profile_tag}>\n"
    )
    if has_avatar:
        text += f"\n{prompt_cfg.input_template.avatar_attached_note}"

    input_parts = [InputPart(kind="text", text=text)]
    if has_avatar:
        input_parts.append(InputPart(kind="image", mime_type=avatar_mime, data=avatar_bytes))

    questions: Dict[str, QuestionSpec] = {}
    if group_cfg.enable_spam:
        q = prompt_cfg.questions[Q_SPAM_SCORE]
        questions[Q_SPAM_SCORE] = QuestionSpec(
            type=q.type,
            instructions=q.instructions,
            score_criteria=list(q.score_criteria),
        )
    if group_cfg.enable_crawling_bot:
        q = prompt_cfg.questions[Q_CRAWLING_BOT_SCORE]
        questions[Q_CRAWLING_BOT_SCORE] = QuestionSpec(
            type=q.type,
            instructions=q.instructions,
            score_criteria=list(q.score_criteria),
        )
    if group_cfg.enable_language and allowed_langs:
        q = prompt_cfg.questions[Q_LANGUAGE_MATCH_SCORE]
        questions[Q_LANGUAGE_MATCH_SCORE] = QuestionSpec(
            type=q.type,
            instructions=q.instructions.replace("{{allowed_languages}}", ", ".join(allowed_langs)),
            score_criteria=list(q.score_criteria),
        )

    detect_q = prompt_cfg.questions[Q_DETECTED_LANGUAGE]
    lang_choices = dict(prompt_cfg.language_descriptions.common)
    for code in allowed_langs:
        if code not in lang_choices:
            lang_choices[code] = prompt_cfg.language_prompt_desc(code)
    for code, desc in detect_q.choice_criteria.items():
        lang_choices[code] = desc
    questions[Q_DETECTED_LANGUAGE] = QuestionSpec(
        type=detect_q.type,
        instructions=detect_q.instructions,
        choice_criteria=lang_choices,
    )

    if group_cfg.enable_authenticity:
        q = prompt_cfg.questions[Q_AUTHENTICITY_SCORE]
        questions[Q_AUTHENTICITY_SCORE] = QuestionSpec(
            type=q.type,
            instructions=q.instructions,
            score_criteria=list(q.score_criteria),
        )
    if has_avatar:
        q = prompt_cfg.questions[Q_AVATAR_RISK]
        questions[Q_AVATAR_RISK] = QuestionSpec(
            type=q.type,
            instructions=q.instructions,
        )
    if custom_rules:
        q = prompt_cfg.questions[Q_CUSTOM_RULES_VIOLATION]
        questions[Q_CUSTOM_RULES_VIOLATION] = QuestionSpec(
            type=q.type,
            instructions=q.instructions.replace("{{custom_rules}}", custom_rules),
            score_criteria=list(q.score_criteria),
        )

    overall_q = prompt_cfg.questions[Q_OVERALL_RISK]
    questions[Q_OVERALL_RISK] = QuestionSpec(
        type=overall_q.type,
        instructions=overall_q.instructions,
        choice_criteria=dict(overall_q.choice_criteria),
    )

    return DecisionRequest(model=model, input_parts=input_parts, questions=questions)


# ---------------------------------------------------------------------------
# Scoring & Policy Engine (parity with internal/evaluator/evaluator.go)
# ---------------------------------------------------------------------------


def _normalize_score_answer(ans: Answer, num_levels: int) -> DimensionScore:
    ds = DimensionScore(
        enabled=True,
        confidence=float(ans.confidence or 0.0),
        probabilities=dict(ans.probabilities) if ans.probabilities else {},
    )
    if ans.score is None:
        return ds
    ds.raw_score = float(ans.score)
    denom = float(num_levels - 1)
    if denom <= 0:
        denom = 4.0
    ds.score = clamp01(float(ans.score) / denom)
    return ds


def map_answers_to_result(
    req: DecisionRequest,
    resp: DecisionResponse,
    provider_name: str,
    provider_type: str,
) -> EvaluationResult:
    res = EvaluationResult(
        provider_name=provider_name,
        provider_type=provider_type,
        model=resp.model,
        input_tokens=resp.usage.input_tokens,
        output_tokens=resp.usage.output_tokens,
        latency_ms=resp.latency_ms,
    )

    if Q_SPAM_SCORE in req.questions and Q_SPAM_SCORE in resp.answers:
        q = req.questions[Q_SPAM_SCORE]
        res.spam = _normalize_score_answer(resp.answers[Q_SPAM_SCORE], len(q.score_criteria or []))
    if Q_CRAWLING_BOT_SCORE in req.questions and Q_CRAWLING_BOT_SCORE in resp.answers:
        q = req.questions[Q_CRAWLING_BOT_SCORE]
        res.crawling_bot = _normalize_score_answer(resp.answers[Q_CRAWLING_BOT_SCORE], len(q.score_criteria or []))
    if Q_LANGUAGE_MATCH_SCORE in req.questions and Q_LANGUAGE_MATCH_SCORE in resp.answers:
        q = req.questions[Q_LANGUAGE_MATCH_SCORE]
        res.language_match = _normalize_score_answer(resp.answers[Q_LANGUAGE_MATCH_SCORE], len(q.score_criteria or []))
    if Q_DETECTED_LANGUAGE in resp.answers:
        ans = resp.answers[Q_DETECTED_LANGUAGE]
        norm = normalize_language_code(ans.choice)
        res.detected_language = norm if norm else ans.choice
        res.detected_language_confidence = float(ans.confidence or 0.0)
        if ans.probabilities:
            res.detected_language_probabilities = dict(ans.probabilities)
    if Q_AUTHENTICITY_SCORE in req.questions and Q_AUTHENTICITY_SCORE in resp.answers:
        q = req.questions[Q_AUTHENTICITY_SCORE]
        res.profile_authenticity = _normalize_score_answer(resp.answers[Q_AUTHENTICITY_SCORE], len(q.score_criteria or []))
    if Q_AVATAR_RISK in req.questions and Q_AVATAR_RISK in resp.answers:
        ans = resp.answers[Q_AVATAR_RISK]
        if ans.noul is not None:
            raw_val = float(ans.noul)
            res.avatar_risk = DimensionScore(
                enabled=True,
                score=clamp01(raw_val),
                raw_score=raw_val,
                confidence=float(ans.confidence or 0.0),
            )
    if Q_CUSTOM_RULES_VIOLATION in req.questions and Q_CUSTOM_RULES_VIOLATION in resp.answers:
        q = req.questions[Q_CUSTOM_RULES_VIOLATION]
        res.custom_rules_violation = _normalize_score_answer(
            resp.answers[Q_CUSTOM_RULES_VIOLATION], len(q.score_criteria or [])
        )
    if Q_OVERALL_RISK in resp.answers:
        ans = resp.answers[Q_OVERALL_RISK]
        res.overall_risk_choice = ans.choice
        res.overall_risk_confidence = float(ans.confidence or 0.0)

    return res


def compute_effective_language_match(res: EvaluationResult, allowed: Sequence[str]) -> float:
    effective = clamp01(res.language_match.score)
    if res.detected_language_probabilities:
        allowed_prob = 0.0
        for code, prob in res.detected_language_probabilities.items():
            if has_allowed_language(allowed, code):
                allowed_prob += float(prob)
        allowed_prob = clamp01(allowed_prob)
        if allowed_prob > effective:
            effective = allowed_prob
    elif res.detected_language and has_allowed_language(allowed, res.detected_language):
        conf = clamp01(res.detected_language_confidence)
        if conf > effective:
            effective = conf
    return effective


def apply_policy(cfg: GroupConfig, res: EvaluationResult) -> None:
    weighted_sum = 0.0
    weight_total = 0.0

    if res.spam.enabled and cfg.enable_spam:
        weighted_sum += res.spam.score * cfg.weight_spam
        weight_total += cfg.weight_spam
    if res.crawling_bot.enabled and cfg.enable_crawling_bot:
        weighted_sum += res.crawling_bot.score * cfg.weight_crawling_bot
        weight_total += cfg.weight_crawling_bot

    allowed = normalize_languages(cfg.allowed_languages)
    lang_active = res.language_match.enabled and cfg.enable_language and len(allowed) > 0
    lang_risk = 0.0
    if lang_active:
        effective_match = compute_effective_language_match(res, allowed)
        lang_risk = clamp01(1.0 - effective_match)
        weighted_sum += lang_risk * cfg.weight_language
        weight_total += cfg.weight_language

    if res.profile_authenticity.enabled and cfg.enable_authenticity:
        auth_risk = clamp01(1.0 - res.profile_authenticity.score)
        weighted_sum += auth_risk * cfg.weight_authenticity
        weight_total += cfg.weight_authenticity

    composite = clamp01(weighted_sum / weight_total) if weight_total > 0 else 0.0

    reasons: List[str] = []
    hard_reject = False
    custom_rules_borderline = False

    # Custom group rules take highest priority over built-in heuristics when configured.
    if (
        res.custom_rules_violation is not None
        and res.custom_rules_violation.enabled
        and str(cfg.custom_rules or "").strip()
    ):
        cr_score = clamp01(res.custom_rules_violation.score)
        cr_reject = (
            cfg.custom_rules_reject_threshold
            if cfg.custom_rules_reject_threshold > 0
            else DEFAULT_CUSTOM_RULES_REJECT_THRESHOLD
        )
        cr_borderline = cfg.borderline_threshold if cfg.borderline_threshold > 0 else 0.45
        if cr_borderline >= cr_reject:
            cr_borderline = max(0.05, cr_reject - 0.15)
        composite = max(composite, cr_score)
        if cr_score >= cr_reject:
            hard_reject = True
            reasons.append(f"custom_rules_violation={cr_score:.2f} >= {cr_reject:.2f}")
        elif cr_score >= cr_borderline:
            custom_rules_borderline = True
            reasons.append(f"custom_rules_violation={cr_score:.2f} >= {cr_borderline:.2f} (borderline)")

    if res.spam.enabled and cfg.enable_spam and res.spam.score >= cfg.spam_reject_threshold:
        hard_reject = True
        reasons.append(f"spam_score={res.spam.score:.2f} >= {cfg.spam_reject_threshold:.2f}")
    if res.crawling_bot.enabled and cfg.enable_crawling_bot and res.crawling_bot.score >= cfg.crawling_bot_reject_threshold:
        hard_reject = True
        reasons.append(f"crawling_bot_score={res.crawling_bot.score:.2f} >= {cfg.crawling_bot_reject_threshold:.2f}")
    if lang_active and lang_risk >= cfg.language_mismatch_threshold:
        hard_reject = True
        reasons.append(
            f"language_mismatch={lang_risk:.2f} >= {cfg.language_mismatch_threshold:.2f} "
            f"(detected={res.detected_language}, allowed={','.join(allowed)})"
        )
    if res.avatar_risk is not None and res.avatar_risk.enabled and cfg.enable_avatar_image:
        if res.avatar_risk.score >= 0.85:
            composite = max(composite, clamp01(0.5 * composite + 0.5 * res.avatar_risk.score))
            reasons.append(f"avatar_risk={res.avatar_risk.score:.2f} (high)")
        elif res.avatar_risk.score >= 0.65:
            composite = max(composite, clamp01(composite + 0.10))
            reasons.append(f"avatar_risk={res.avatar_risk.score:.2f} (elevated)")

    res.composite_risk = round2(composite)

    if res.composite_risk >= cfg.composite_reject_threshold:
        hard_reject = True
        reasons.append(f"composite_risk={res.composite_risk:.2f} >= {cfg.composite_reject_threshold:.2f}")

    if hard_reject:
        res.verdict = VERDICT_REJECT
    elif custom_rules_borderline or res.composite_risk >= cfg.borderline_threshold or res.overall_risk_choice == "suspicious":
        res.verdict = VERDICT_BORDERLINE
        if not reasons:
            reasons.append(f"borderline_risk={res.composite_risk:.2f} >= {cfg.borderline_threshold:.2f}")
    else:
        res.verdict = VERDICT_APPROVE

    res.reasons = reasons


# ---------------------------------------------------------------------------
# Multi-Provider Decisions Client
# ---------------------------------------------------------------------------


class ProviderError(RuntimeError):
    def __init__(self, message: str, status_code: Optional[int] = None, retryable: bool = False):
        super().__init__(message)
        self.status_code = status_code
        self.retryable = retryable


def _normalize_image_bytes(data: bytes, mime_type: str) -> Tuple[bytes, str]:
    """Convert animated GIF images to compressed JPEG (via optional Pillow) and normalize MIME."""
    mime = (mime_type or "").split(";", 1)[0].strip().lower()
    is_gif = mime == "image/gif" or data.startswith((b"GIF87a", b"GIF89a"))
    if is_gif:
        try:
            import io
            from PIL import Image
        except ImportError as exc:
            raise ValueError(
                "GIF avatar conversion to JPEG requires Pillow (pip install pillow)"
            ) from exc
        with Image.open(io.BytesIO(data)) as img:
            img.seek(0)
            rgba = img.convert("RGBA")
            w, h = rgba.size
            if w > DEFAULT_AVATAR_MAX_DIM or h > DEFAULT_AVATAR_MAX_DIM:
                rgba.thumbnail((DEFAULT_AVATAR_MAX_DIM, DEFAULT_AVATAR_MAX_DIM))
            bg = Image.new("RGB", rgba.size, (255, 255, 255))
            bg.paste(rgba, mask=rgba.split()[3])
            out_bytes = b""
            for q in (DEFAULT_AVATAR_JPEG_QUALITY, 65, 50):
                buf = io.BytesIO()
                bg.save(buf, format="JPEG", quality=q, optimize=True)
                out_bytes = buf.getvalue()
                if len(out_bytes) <= 1024 * 1024:
                    break
            return out_bytes, "image/jpeg"

    if not mime or mime == "application/octet-stream":
        if data.startswith(b"\x89PNG\r\n\x1a\n"):
            mime = "image/png"
        elif data.startswith(b"\xff\xd8\xff"):
            mime = "image/jpeg"
        elif data.startswith(b"RIFF") and data[8:12] == b"WEBP":
            mime = "image/webp"
        else:
            mime = "image/jpeg"
    return data, mime


def _jev_image_format(data: bytes, mime_type: str) -> Tuple[str, bytes]:
    norm_data, norm_mime = _normalize_image_bytes(data, mime_type)
    if norm_mime == "image/png" or norm_data.startswith(b"\x89PNG\r\n\x1a\n"):
        return "png", norm_data
    if norm_mime in ("image/jpeg", "image/jpg") or norm_data.startswith(b"\xff\xd8\xff"):
        return "jpg", norm_data
    raise ValueError(
        f"jev provider only supports png, jpg, jpeg, or gif (converted to jpg) images, got {norm_mime!r}"
    )


def _score_criterion_to_openai_level(idx: int, text: str) -> Dict[str, str]:
    trimmed = text.strip()
    if ":" in trimmed:
        before, after = trimmed.split(":", 1)
        label = before.strip()
        desc = after.strip()
        if label and len(label) <= 48 and desc:
            return {"label": label, "description": desc}
    return {"label": f"Level {idx}", "description": trimmed}


def encode_gemini_request(model: str, req: DecisionRequest) -> Dict[str, Any]:
    if not req.input_parts:
        raise ValueError("decision request input cannot be empty")
    if not req.questions:
        raise ValueError("decision request questions cannot be empty")

    if len(req.input_parts) == 1 and req.input_parts[0].kind == "text":
        input_field: Any = req.input_parts[0].text
    else:
        parts: List[Dict[str, Any]] = []
        for p in req.input_parts:
            if p.kind == "text":
                parts.append({"type": "text", "text": p.text})
            elif p.kind == "image":
                img_data, mime = _normalize_image_bytes(p.data, p.mime_type or "image/jpeg")
                parts.append(
                    {
                        "type": "image",
                        "mime_type": mime,
                        "data": base64.b64encode(img_data).decode("ascii"),
                    }
                )
            else:
                raise ValueError(f"unsupported input kind {p.kind!r}")
        input_field = parts

    questions_field: Dict[str, Dict[str, Any]] = {}
    for key, q in req.questions.items():
        gq: Dict[str, Any] = {"type": q.type, "instructions": q.instructions}
        if q.type == "score":
            gq["criteria"] = list(q.score_criteria or [])
        elif q.type == "choice":
            gq["criteria"] = dict(q.choice_criteria or {})
        elif q.type == "noul":
            pass
        else:
            raise ValueError(f"question {key!r}: unsupported type {q.type!r}")
        questions_field[key] = gq

    return {"model": model, "input": input_field, "questions": questions_field}


def encode_openai_request(model: str, req: DecisionRequest) -> Tuple[Dict[str, Any], List[str]]:
    if not req.input_parts:
        raise ValueError("decision request input cannot be empty")
    if not req.questions:
        raise ValueError("decision request questions cannot be empty")

    if len(req.input_parts) == 1 and req.input_parts[0].kind == "text":
        input_field: Any = req.input_parts[0].text
    else:
        content: List[Dict[str, Any]] = []
        for p in req.input_parts:
            if p.kind == "text":
                content.append({"type": "input_text", "text": p.text})
            elif p.kind == "image":
                img_data, mime = _normalize_image_bytes(p.data, p.mime_type or "image/jpeg")
                b64 = base64.b64encode(img_data).decode("ascii")
                content.append({"type": "input_image", "image_url": f"data:{mime};base64,{b64}"})
            else:
                raise ValueError(f"unsupported input kind {p.kind!r}")
        input_field = [{"role": "user", "content": content}]

    ordered_keys = sorted(req.questions.keys())
    questions_field: List[Dict[str, Any]] = []
    for key in ordered_keys:
        q = req.questions[key]
        if q.type == "noul":
            questions_field.append({"type": "predicate", "name": key, "instructions": q.instructions})
        elif q.type == "choice":
            choices = [
                {"value": ck, "description": (q.choice_criteria or {})[ck]}
                for ck in sorted((q.choice_criteria or {}).keys())
            ]
            questions_field.append(
                {
                    "type": "choice",
                    "name": key,
                    "instructions": q.instructions,
                    "choices": choices,
                }
            )
        elif q.type == "score":
            levels = [
                _score_criterion_to_openai_level(idx, txt)
                for idx, txt in enumerate(q.score_criteria or [])
            ]
            questions_field.append(
                {
                    "type": "score",
                    "name": key,
                    "instructions": q.instructions,
                    "levels": levels,
                }
            )
        else:
            raise ValueError(f"question {key!r}: unsupported type {q.type!r}")

    return {"model": model, "input": input_field, "questions": questions_field}, ordered_keys


def encode_jev_request(model: str, req: DecisionRequest) -> Tuple[Dict[str, Any], bool]:
    if not req.input_parts:
        raise ValueError("decision request input cannot be empty")
    if not req.questions:
        raise ValueError("decision request questions cannot be empty")

    assets: Dict[str, Dict[str, Any]] = {}
    has_images = False
    if len(req.input_parts) == 1 and req.input_parts[0].kind == "text":
        state_field: Any = req.input_parts[0].text
    else:
        items: List[Any] = []
        img_idx = 0
        for p in req.input_parts:
            if p.kind == "text":
                items.append(p.text)
            elif p.kind == "image":
                fmt, img_data = _jev_image_format(p.data, p.mime_type or "image/jpeg")
                ref = f"__tg_avatar_img_{img_idx}__"
                img_idx += 1
                assets[ref] = {
                    "type": "image",
                    "format": fmt,
                    "data_base64": base64.b64encode(img_data).decode("ascii"),
                }
                items.append(ref)
                has_images = True
            else:
                raise ValueError(f"unsupported input kind {p.kind!r}")
        state_field = items

    questions_field: Dict[str, Dict[str, Any]] = {}
    for key, q in req.questions.items():
        jq: Dict[str, Any] = {"type": q.type, "instructions": q.instructions}
        if q.type == "score":
            jq["criteria"] = list(q.score_criteria or [])
        elif q.type == "choice":
            jq["criteria"] = dict(q.choice_criteria or {})
        elif q.type == "noul":
            pass
        else:
            raise ValueError(f"question {key!r}: unsupported type {q.type!r}")
        questions_field[key] = jq

    payload: Dict[str, Any] = {"model": model, "state": state_field, "questions": questions_field}
    if assets:
        payload["assets"] = assets
    return payload, has_images


def _scalar_to_str(val: Any) -> str:
    if val is None:
        return ""
    if isinstance(val, bool):
        return "true" if val else "false"
    return str(val)


def _parse_probabilities(raw: Any) -> Dict[str, float]:
    if not raw:
        return {}
    if isinstance(raw, dict):
        return {str(k): float(v) for k, v in raw.items()}
    if isinstance(raw, list):
        out: Dict[str, float] = {}
        for item in raw:
            if not isinstance(item, dict):
                continue
            key = _scalar_to_str(item.get("key") if item.get("key") is not None else item.get("value"))
            if key != "":
                out[key] = float(item.get("probability", 0.0))
        return out
    raise ValueError(f"unexpected probabilities JSON shape: {type(raw).__name__}")


def _parse_openai_score_probabilities(raw: Any) -> Tuple[Dict[str, float], Dict[str, str]]:
    if not raw:
        return {}, {}
    if isinstance(raw, dict):
        return {str(k): float(v) for k, v in raw.items()}, {}
    if isinstance(raw, list):
        if raw and all(isinstance(item, (int, float)) for item in raw):
            return {str(idx): float(val) for idx, val in enumerate(raw)}, {}
        probs: Dict[str, float] = {}
        legend: Dict[str, str] = {}
        for idx, item in enumerate(raw):
            if not isinstance(item, dict):
                continue
            val_key = item.get("key") if item.get("key") is not None else item.get("value")
            k = _scalar_to_str(val_key) if val_key is not None else str(idx)
            probs[k] = float(item.get("probability", 0.0))
            if item.get("label"):
                legend[k] = str(item["label"])
        return probs, legend
    raise ValueError(f"unexpected score probabilities JSON shape: {type(raw).__name__}")


def decode_map_decisions_response(
    raw_bytes: bytes,
    provider_name: str,
    fallback_model: str,
    latency_ms: int,
) -> DecisionResponse:
    try:
        raw = json.loads(raw_bytes.decode("utf-8"))
    except Exception as exc:
        raise ProviderError(f"decode {provider_name} decisions response failed: {exc}") from exc
    if not isinstance(raw, dict):
        raise ProviderError(f"{provider_name} decisions response must be a JSON object")

    raw_answers = raw.get("answers")
    if not isinstance(raw_answers, dict) or not raw_answers:
        raise ProviderError(f"{provider_name} decisions response contained no answers")

    answers: Dict[str, Answer] = {}
    for key, a in raw_answers.items():
        if not isinstance(a, dict):
            continue
        a_type = str(a.get("type", "")).strip().lower()
        if a_type == "refusal":
            raise ProviderError(f"provider {provider_name!r} refused question {key!r}")
        probs = _parse_probabilities(a.get("probabilities"))
        answers[key] = Answer(
            type=a_type,
            noul=float(a["noul"]) if a.get("noul") is not None else None,
            choice=str(a.get("choice", "") or ""),
            score=float(a["score"]) if a.get("score") is not None else None,
            confidence=float(a.get("confidence", 0.0) or 0.0),
            probabilities=probs,
            legend=dict(a["legend"]) if isinstance(a.get("legend"), dict) else {},
        )

    raw_usage = raw.get("usage") if isinstance(raw.get("usage"), dict) else {}
    in_tok = first_non_zero(
        int(raw_usage.get("total_input_tokens") or 0),
        int(raw_usage.get("input_tokens") or 0),
        int(raw_usage.get("prompt_tokens") or 0),
    )
    out_tok = first_non_zero(
        int(raw_usage.get("total_output_tokens") or 0),
        int(raw_usage.get("output_tokens") or 0),
        int(raw_usage.get("completion_tokens") or 0),
    )
    total_tok = int(raw_usage.get("total_tokens") or 0) or (in_tok + out_tok)

    model = str(raw.get("model") or fallback_model)
    return DecisionResponse(
        model=model,
        answers=answers,
        usage=Usage(input_tokens=in_tok, output_tokens=out_tok, total_tokens=total_tok),
        latency_ms=latency_ms,
    )


def decode_openai_response(
    raw_bytes: bytes,
    provider_name: str,
    fallback_model: str,
    ordered_keys: List[str],
    latency_ms: int,
) -> DecisionResponse:
    try:
        raw = json.loads(raw_bytes.decode("utf-8"))
    except Exception as exc:
        raise ProviderError(f"decode openai decisions response failed: {exc}") from exc
    if not isinstance(raw, dict):
        raise ProviderError("openai decisions response must be a JSON object")

    raw_answers = raw.get("answers")
    if not isinstance(raw_answers, list) or not raw_answers:
        raise ProviderError("openai decisions response contained no answers")

    answers: Dict[str, Answer] = {}
    for idx, a in enumerate(raw_answers):
        if not isinstance(a, dict):
            continue
        key = str(a.get("name") or "").strip()
        if not key and idx < len(ordered_keys):
            key = ordered_keys[idx]
        if not key:
            raise ProviderError(f"openai decisions response answer[{idx}] missing name")

        a_type = str(a.get("type", "")).strip().lower()
        if a_type == "refusal":
            raise ProviderError(f"provider {provider_name!r} refused question {key!r}")
        if a_type == "predicate":
            if a.get("probability") is None:
                raise ProviderError(f"openai predicate answer {key!r} missing probability")
            pval = float(a["probability"])
            answers[key] = Answer(type="noul", noul=pval, confidence=pval)
        elif a_type == "choice":
            probs = _parse_probabilities(a.get("probabilities"))
            answers[key] = Answer(
                type="choice",
                choice=_scalar_to_str(a.get("choice")),
                confidence=float(a.get("confidence", 0.0) or 0.0),
                probabilities=probs,
            )
        elif a_type == "score":
            probs, legend = _parse_openai_score_probabilities(a.get("probabilities"))
            answers[key] = Answer(
                type="score",
                score=float(a["score"]) if a.get("score") is not None else None,
                confidence=float(a.get("confidence", 0.0) or 0.0),
                probabilities=probs,
                legend=legend,
            )
        else:
            raise ProviderError(f"openai decisions response answer {key!r}: unsupported type {a_type!r}")

    raw_usage = raw.get("usage") if isinstance(raw.get("usage"), dict) else {}
    in_tok = first_non_zero(
        int(raw_usage.get("input_tokens") or 0),
        int(raw_usage.get("prompt_tokens") or 0),
        int(raw_usage.get("total_input_tokens") or 0),
    )
    out_tok = first_non_zero(
        int(raw_usage.get("output_tokens") or 0),
        int(raw_usage.get("completion_tokens") or 0),
        int(raw_usage.get("total_output_tokens") or 0),
    )
    total_tok = int(raw_usage.get("total_tokens") or 0) or (in_tok + out_tok)

    model = str(raw.get("model") or fallback_model)
    return DecisionResponse(
        model=model,
        answers=answers,
        usage=Usage(input_tokens=in_tok, output_tokens=out_tok, total_tokens=total_tok),
        latency_ms=latency_ms,
    )


def _extract_error_message(body: bytes) -> str:
    try:
        parsed = json.loads(body.decode("utf-8", errors="replace"))
        if isinstance(parsed, dict):
            err = parsed.get("error")
            if isinstance(err, dict) and err.get("message"):
                return truncate_string(str(err["message"]), 500)
            if parsed.get("message"):
                return truncate_string(str(parsed["message"]), 500)
    except Exception:
        pass
    text = body.decode("utf-8", errors="replace").strip()
    if not text:
        return "empty error response"
    return truncate_string(text, 500)


def _post_json_with_retry(
    url: str,
    payload_bytes: bytes,
    headers_fn: Callable[[], Dict[str, str]],
    provider_name: str,
    timeout: float,
    max_retries: int,
) -> Tuple[bytes, int]:
    retries = max(0, max_retries)
    last_err: Optional[Exception] = None

    for attempt in range(retries + 1):
        if attempt > 0:
            backoff = 0.3 * (2 ** (attempt - 1))
            time.sleep(backoff)

        headers = {"Content-Type": "application/json"}
        headers.update(headers_fn())

        req = urllib.request.Request(url, data=payload_bytes, headers=headers, method="POST")
        start = time.monotonic()
        try:
            with urllib.request.urlopen(req, timeout=timeout) as resp:
                body = resp.read(8 * 1024 * 1024)
                latency_ms = int((time.monotonic() - start) * 1000)
                return body, latency_ms
        except urllib.error.HTTPError as exc:
            body = exc.read(8 * 1024 * 1024) if exc.fp is not None else b""
            retryable = exc.code == 429 or exc.code >= 500
            last_err = ProviderError(
                f"provider {provider_name} returned HTTP {exc.code}: {_extract_error_message(body)}",
                status_code=exc.code,
                retryable=retryable,
            )
            if not retryable:
                raise last_err from None
        except urllib.error.URLError as exc:
            last_err = ProviderError(f"provider {provider_name} network error: {exc.reason}", retryable=True)
        except TimeoutError:
            last_err = ProviderError(f"provider {provider_name} request timed out after {timeout}s", retryable=True)

    assert last_err is not None
    raise last_err


class DecisionsClient:
    def __init__(
        self,
        provider_type: str,
        model: str,
        endpoint: str,
        headers_fn: Callable[[], Dict[str, str]],
        timeout: float = 15.0,
        max_retries: int = 1,
    ):
        self.provider_type = provider_type
        self.provider_name = provider_type
        self.model = model
        self.endpoint = endpoint
        self._headers_fn = headers_fn
        self.timeout = timeout
        self.max_retries = max_retries

    def decide(self, req: DecisionRequest) -> DecisionResponse:
        model = (req.model or self.model).strip()
        if not model:
            raise ValueError(f"{self.provider_type} model is required")

        extra_headers: Dict[str, str] = {}
        if self.provider_type == "gemini":
            body_obj = encode_gemini_request(model, req)
            ordered_keys: List[str] = []
        elif self.provider_type == "openai":
            body_obj, ordered_keys = encode_openai_request(model, req)
        elif self.provider_type == "jev":
            body_obj, has_images = encode_jev_request(model, req)
            ordered_keys = []
            if has_images:
                extra_headers[TYPESAFE_DANGER_ZONE_IMAGES_HEADER] = "true"
        else:
            raise ValueError(f"unsupported provider type {self.provider_type!r}")

        def merged_headers() -> Dict[str, str]:
            h = dict(self._headers_fn())
            h.update(extra_headers)
            return h

        payload_bytes = json.dumps(body_obj, ensure_ascii=False).encode("utf-8")
        raw_resp, latency_ms = _post_json_with_retry(
            url=self.endpoint,
            payload_bytes=payload_bytes,
            headers_fn=merged_headers,
            provider_name=self.provider_name,
            timeout=self.timeout,
            max_retries=self.max_retries,
        )
        if self.provider_type == "openai":
            return decode_openai_response(raw_resp, self.provider_name, model, ordered_keys, latency_ms)
        return decode_map_decisions_response(raw_resp, self.provider_name, model, latency_ms)


def normalize_provider_name(raw: str) -> str:
    low = raw.strip().lower()
    if low in ("gemini", "openai", "jev"):
        return low
    raise ValueError(f"unsupported provider {raw!r} (expected gemini, openai, or jev)")


def create_client_from_env(
    provider_arg: Optional[str] = None,
    model_arg: Optional[str] = None,
    base_url_arg: Optional[str] = None,
    timeout: float = 15.0,
    max_retries: int = 1,
) -> DecisionsClient:
    raw_provider = (
        provider_arg
        or os.environ.get("AI_PROVIDER", "")
        or os.environ.get("BOT_AI_DEFAULT_PROVIDER", "")
    ).strip()

    if raw_provider:
        provider_type = normalize_provider_name(raw_provider)
    elif os.environ.get("GEMINI_API_KEY", "").strip():
        provider_type = "gemini"
    elif os.environ.get("OPENAI_API_KEY", "").strip():
        provider_type = "openai"
    elif os.environ.get("JEV_API_KEY", "").strip() or os.environ.get("TYPESAFE_API_KEY", "").strip():
        provider_type = "jev"
    else:
        raise ValueError(
            "No AI provider credentials found in environment variables. "
            "Set AI_API_KEY (with --provider) or GEMINI_API_KEY / OPENAI_API_KEY / TYPESAFE_API_KEY."
        )

    model = (model_arg or os.environ.get("AI_MODEL", "")).strip()
    if not model:
        raise ValueError(f"{provider_type} requires --model or AI_MODEL environment variable (no built-in default model)")

    common_base_url = (base_url_arg or os.environ.get("AI_BASE_URL", "")).strip().rstrip("/")
    common_api_key = os.environ.get("AI_API_KEY", "").strip()

    if provider_type == "gemini":
        api_key = common_api_key or os.environ.get("GEMINI_API_KEY", "").strip()
        if not api_key:
            raise ValueError("gemini requires AI_API_KEY or GEMINI_API_KEY environment variable")
        endpoint = (common_base_url or os.environ.get("GEMINI_BASE_URL", "").strip().rstrip("/")) or DEFAULT_GEMINI_ENDPOINT
        return DecisionsClient(
            provider_type="gemini",
            model=model,
            endpoint=endpoint,
            headers_fn=lambda: {"x-goog-api-key": api_key},
            timeout=timeout,
            max_retries=max_retries,
        )

    if provider_type == "openai":
        api_key = common_api_key or os.environ.get("OPENAI_API_KEY", "").strip()
        if not api_key:
            raise ValueError("openai requires AI_API_KEY or OPENAI_API_KEY environment variable")
        endpoint = (common_base_url or os.environ.get("OPENAI_BASE_URL", "").strip().rstrip("/")) or DEFAULT_OPENAI_ENDPOINT
        return DecisionsClient(
            provider_type="openai",
            model=model,
            endpoint=endpoint,
            headers_fn=lambda: {"Authorization": f"Bearer {api_key}"},
            timeout=timeout,
            max_retries=max_retries,
        )

    # jev (also compatible with OpenRouter /api/v1/decisions via --base-url / JEV_BASE_URL)
    api_key = (
        common_api_key
        or os.environ.get("JEV_API_KEY", "").strip()
        or os.environ.get("TYPESAFE_API_KEY", "").strip()
    )
    if not api_key:
        raise ValueError("jev requires AI_API_KEY, JEV_API_KEY, or TYPESAFE_API_KEY environment variable")
    endpoint = (common_base_url or os.environ.get("JEV_BASE_URL", "").strip().rstrip("/")) or DEFAULT_JEV_ENDPOINT
    return DecisionsClient(
        provider_type="jev",
        model=model,
        endpoint=endpoint,
        headers_fn=lambda: {"Authorization": f"Bearer {api_key}"},
        timeout=timeout,
        max_retries=max_retries,
    )


def load_env_file(path: Path) -> None:
    """Load KEY=VALUE pairs from a .env file without overwriting existing env vars."""
    if not path.exists():
        raise ValueError(f"env file not found: {path}")
    for raw_line in path.read_text(encoding="utf-8").splitlines():
        line = raw_line.strip()
        if not line or line.startswith("#"):
            continue
        if line.startswith("export "):
            line = line[len("export ") :].strip()
        if "=" not in line:
            continue
        key, val = line.split("=", 1)
        key = key.strip()
        val = val.strip()
        if not key:
            continue
        if len(val) >= 2 and val[0] == val[-1] and val[0] in ('"', "'"):
            val = val[1:-1]
        if key not in os.environ:
            os.environ[key] = val


# ---------------------------------------------------------------------------
# Dataset / Input Loading
# ---------------------------------------------------------------------------


@dataclass
class ExpectedLabels:
    is_spam: Optional[bool] = None
    is_crawling_bot: Optional[bool] = None
    is_custom_rules_violation: Optional[bool] = None
    is_malicious: Optional[bool] = None
    verdict: Optional[str] = None

    def effective_is_malicious(self) -> Optional[bool]:
        if self.is_malicious is not None:
            return self.is_malicious
        if self.is_spam is None and self.is_crawling_bot is None and self.is_custom_rules_violation is None:
            return None
        return bool(self.is_spam) or bool(self.is_crawling_bot) or bool(self.is_custom_rules_violation)

    def to_dict(self) -> Dict[str, Any]:
        return {
            "is_spam": self.is_spam,
            "is_crawling_bot": self.is_crawling_bot,
            "is_custom_rules_violation": self.is_custom_rules_violation,
            "is_malicious": self.effective_is_malicious(),
            "verdict": self.verdict,
        }


@dataclass
class TestSample:
    sample_id: str
    profile: Dict[str, Any]
    expected: ExpectedLabels
    note: str = ""
    group_config_override: Optional[Dict[str, Any]] = None


@dataclass
class LoadedDataset:
    name: str
    dataset_group_config: Dict[str, Any]
    samples: List[TestSample]
    base_dir: Optional[Path]
    is_single_mode: bool


def _parse_expected(raw_expected: Any, fallback_obj: Optional[Dict[str, Any]] = None) -> ExpectedLabels:
    src: Dict[str, Any] = {}
    if isinstance(raw_expected, dict):
        src.update(raw_expected)
    elif raw_expected is not None:
        raise ValueError(f"expected must be an object, got {type(raw_expected).__name__}")

    if fallback_obj:
        for k in ("is_spam", "is_crawling_bot", "is_custom_rules_violation", "is_malicious"):
            if k not in src and k in fallback_obj:
                src[k] = fallback_obj[k]
        if "verdict" not in src:
            if "verdict" in fallback_obj:
                src["verdict"] = fallback_obj["verdict"]
            elif "expected_verdict" in fallback_obj:
                src["verdict"] = fallback_obj["expected_verdict"]

    verdict: Optional[str] = None
    if src.get("verdict") is not None and str(src["verdict"]).strip() != "":
        verdict = str(src["verdict"]).strip().lower()
        if verdict not in VALID_VERDICTS:
            raise ValueError(f"invalid expected verdict {verdict!r} (expected approve, borderline, or reject)")

    return ExpectedLabels(
        is_spam=coerce_bool(src.get("is_spam"), "expected.is_spam"),
        is_crawling_bot=coerce_bool(src.get("is_crawling_bot"), "expected.is_crawling_bot"),
        is_custom_rules_violation=coerce_bool(src.get("is_custom_rules_violation"), "expected.is_custom_rules_violation"),
        is_malicious=coerce_bool(src.get("is_malicious"), "expected.is_malicious"),
        verdict=verdict,
    )


def _parse_sample(item: Any, index: int) -> TestSample:
    if not isinstance(item, dict):
        raise ValueError(f"sample[{index}] must be a JSON object")

    if "profile" in item and isinstance(item["profile"], dict):
        profile = dict(item["profile"])
        sample_id = str(item.get("id") or profile.get("user_id") or f"sample_{index + 1}")
        note = str(item.get("note") or "")
        gc_override = item.get("group_config")
        if gc_override is not None and not isinstance(gc_override, dict):
            raise ValueError(f"sample[{index}].group_config must be an object")
        expected = _parse_expected(item.get("expected"), fallback_obj=None)
        return TestSample(
            sample_id=sample_id,
            profile=profile,
            expected=expected,
            note=note,
            group_config_override=gc_override,
        )

    # Flat profile (e.g. raw profile_json copied from debug logs, optionally with inline label keys)
    profile = {k: v for k, v in item.items() if k not in FLAT_LABEL_KEYS}
    sample_id = str(item.get("id") or profile.get("user_id") or f"sample_{index + 1}")
    note = str(item.get("note") or "")
    gc_override = item.get("group_config")
    if gc_override is not None and not isinstance(gc_override, dict):
        raise ValueError(f"sample[{index}].group_config must be an object")
    expected = _parse_expected(item.get("expected"), fallback_obj=item)
    return TestSample(
        sample_id=sample_id,
        profile=profile,
        expected=expected,
        note=note,
        group_config_override=gc_override,
    )


def _parse_input_text(text: str, source_name: str, is_jsonl_hint: bool, base_dir: Optional[Path]) -> LoadedDataset:
    stripped = text.strip()
    if not stripped:
        raise ValueError(f"input {source_name} is empty")

    if is_jsonl_hint:
        items = [json.loads(line) for line in stripped.splitlines() if line.strip()]
        samples = [_parse_sample(it, idx) for idx, it in enumerate(items)]
        return LoadedDataset(
            name=source_name,
            dataset_group_config={},
            samples=samples,
            base_dir=base_dir,
            is_single_mode=False,
        )

    try:
        parsed = json.loads(stripped)
    except json.JSONDecodeError:
        # Fallback: try JSONL (multiple JSON objects, one per non-empty line)
        items = []
        for line_no, line in enumerate(stripped.splitlines(), start=1):
            ln = line.strip()
            if not ln:
                continue
            try:
                items.append(json.loads(ln))
            except json.JSONDecodeError as exc:
                raise ValueError(f"invalid JSON/JSONL in {source_name} line {line_no}: {exc}") from exc
        samples = [_parse_sample(it, idx) for idx, it in enumerate(items)]
        return LoadedDataset(
            name=source_name,
            dataset_group_config={},
            samples=samples,
            base_dir=base_dir,
            is_single_mode=False,
        )

    if isinstance(parsed, list):
        samples = [_parse_sample(it, idx) for idx, it in enumerate(parsed)]
        return LoadedDataset(
            name=source_name,
            dataset_group_config={},
            samples=samples,
            base_dir=base_dir,
            is_single_mode=False,
        )

    if isinstance(parsed, dict):
        for list_key in ("samples", "cases", "items"):
            if list_key in parsed and isinstance(parsed[list_key], list):
                gc = parsed.get("group_config") or {}
                if not isinstance(gc, dict):
                    raise ValueError("dataset group_config must be an object")
                samples = [_parse_sample(it, idx) for idx, it in enumerate(parsed[list_key])]
                return LoadedDataset(
                    name=str(parsed.get("name") or source_name),
                    dataset_group_config=gc,
                    samples=samples,
                    base_dir=base_dir,
                    is_single_mode=False,
                )
        # Single sample object: promote top-level group_config into dataset_group_config
        # so report meta reflects it and CLI flags cleanly override it.
        sample = _parse_sample(parsed, 0)
        single_gc = dict(sample.group_config_override) if sample.group_config_override else {}
        sample.group_config_override = None
        return LoadedDataset(
            name=source_name,
            dataset_group_config=single_gc,
            samples=[sample],
            base_dir=base_dir,
            is_single_mode=True,
        )

    raise ValueError(f"unsupported JSON root type in {source_name}: {type(parsed).__name__}")


def load_dataset(input_path: Optional[str], inline_json: Optional[str]) -> LoadedDataset:
    if inline_json is not None and input_path is not None:
        raise ValueError("cannot specify both --input and --json")
    if inline_json is not None:
        return _parse_input_text(inline_json, source_name="inline_json", is_jsonl_hint=False, base_dir=Path.cwd())
    if input_path == "-":
        return _parse_input_text(sys.stdin.read(), source_name="stdin", is_jsonl_hint=False, base_dir=Path.cwd())
    if input_path is None:
        raise ValueError("either --input <path> (or positional file) or --json '<json>' is required")
    path = Path(input_path)
    if not path.exists():
        raise ValueError(f"input file not found: {path}")
    is_jsonl = path.suffix.lower() == ".jsonl"
    return _parse_input_text(
        path.read_text(encoding="utf-8"),
        source_name=path.name,
        is_jsonl_hint=is_jsonl,
        base_dir=path.resolve().parent,
    )


# ---------------------------------------------------------------------------
# Metrics Computation
# ---------------------------------------------------------------------------


def _safe_div(num: float, den: float) -> Optional[float]:
    if den <= 0:
        return None
    return num / den


def _compute_binary_metrics(pairs: Sequence[Tuple[bool, bool]]) -> Dict[str, Any]:
    tp = tn = fp = fn = 0
    for truth, pred in pairs:
        if truth and pred:
            tp += 1
        elif not truth and not pred:
            tn += 1
        elif not truth and pred:
            fp += 1
        else:
            fn += 1
    total = tp + tn + fp + fn
    correct = tp + tn
    precision = _safe_div(tp, tp + fp)
    recall = _safe_div(tp, tp + fn)
    f1: Optional[float] = None
    if precision is not None and recall is not None and (precision + recall) > 0:
        f1 = 2 * precision * recall / (precision + recall)
    return {
        "total": total,
        "correct": correct,
        "accuracy": _safe_div(correct, total),
        "tp": tp,
        "tn": tn,
        "fp": fp,
        "fn": fn,
        "precision": precision,
        "recall": recall,
        "f1": f1,
    }


def _percentile(values: Sequence[float], pct: float) -> Optional[float]:
    if not values:
        return None
    sorted_vals = sorted(values)
    idx = (len(sorted_vals) - 1) * pct
    low = math.floor(idx)
    high = math.ceil(idx)
    if low == high:
        return sorted_vals[low]
    return sorted_vals[low] + (sorted_vals[high] - sorted_vals[low]) * (idx - low)


def evaluate_sample_predictions(
    cfg: GroupConfig,
    expected: ExpectedLabels,
    res: EvaluationResult,
) -> Dict[str, Any]:
    pred_is_spam = bool(res.spam.enabled and res.spam.score >= cfg.spam_reject_threshold)
    pred_is_crawling_bot = bool(res.crawling_bot.enabled and res.crawling_bot.score >= cfg.crawling_bot_reject_threshold)
    cr_reject = (
        cfg.custom_rules_reject_threshold
        if cfg.custom_rules_reject_threshold > 0
        else DEFAULT_CUSTOM_RULES_REJECT_THRESHOLD
    )
    pred_is_custom_rules_violation = bool(
        res.custom_rules_violation is not None
        and res.custom_rules_violation.enabled
        and res.custom_rules_violation.score >= cr_reject
    )
    pred_malicious_strict = res.verdict == VERDICT_REJECT
    pred_malicious_intercept = res.verdict in (VERDICT_REJECT, VERDICT_BORDERLINE)

    checks: Dict[str, Optional[bool]] = {
        "spam": (pred_is_spam == expected.is_spam) if expected.is_spam is not None else None,
        "crawling_bot": (pred_is_crawling_bot == expected.is_crawling_bot) if expected.is_crawling_bot is not None else None,
        "custom_rules_violation": (
            (pred_is_custom_rules_violation == expected.is_custom_rules_violation)
            if expected.is_custom_rules_violation is not None
            else None
        ),
        "malicious_strict": (
            (pred_malicious_strict == expected.effective_is_malicious())
            if expected.effective_is_malicious() is not None
            else None
        ),
        "malicious_intercept": (
            (pred_malicious_intercept == expected.effective_is_malicious())
            if expected.effective_is_malicious() is not None
            else None
        ),
        "verdict": (res.verdict == expected.verdict) if expected.verdict is not None else None,
    }

    applicable = [v for v in checks.values() if v is not None]
    if not applicable:
        status = "N/A"
    elif all(applicable):
        status = "PASS"
    else:
        status = "FAIL"

    return {
        "pred_is_spam": pred_is_spam,
        "pred_is_crawling_bot": pred_is_crawling_bot,
        "pred_is_custom_rules_violation": pred_is_custom_rules_violation,
        "pred_malicious_strict": pred_malicious_strict,
        "pred_malicious_intercept": pred_malicious_intercept,
        "checks": checks,
        "match_status": status,
    }


def compute_summary(records: Sequence[Dict[str, Any]]) -> Dict[str, Any]:
    total_samples = len(records)
    succeeded = [r for r in records if r.get("status") == "ok"]
    failed = [r for r in records if r.get("status") == "error"]

    verdict_dist = {v: 0 for v in VALID_VERDICTS}
    spam_pairs: List[Tuple[bool, bool]] = []
    bot_pairs: List[Tuple[bool, bool]] = []
    custom_rules_pairs: List[Tuple[bool, bool]] = []
    strict_pairs: List[Tuple[bool, bool]] = []
    intercept_pairs: List[Tuple[bool, bool]] = []
    verdict_matrix = {t: {p: 0 for p in VALID_VERDICTS} for t in VALID_VERDICTS}
    verdict_total = 0
    verdict_correct = 0

    latencies: List[float] = []
    total_in_tok = 0
    total_out_tok = 0
    total_tok = 0

    for rec in succeeded:
        res = rec["result"]
        exp = rec["expected"]
        pred = rec["predictions"]

        v = res["verdict"]
        if v in verdict_dist:
            verdict_dist[v] += 1

        if exp["is_spam"] is not None:
            spam_pairs.append((bool(exp["is_spam"]), bool(pred["pred_is_spam"])))
        if exp["is_crawling_bot"] is not None:
            bot_pairs.append((bool(exp["is_crawling_bot"]), bool(pred["pred_is_crawling_bot"])))
        if exp.get("is_custom_rules_violation") is not None:
            custom_rules_pairs.append(
                (bool(exp["is_custom_rules_violation"]), bool(pred["pred_is_custom_rules_violation"]))
            )
        if exp["is_malicious"] is not None:
            strict_pairs.append((bool(exp["is_malicious"]), bool(pred["pred_malicious_strict"])))
            intercept_pairs.append((bool(exp["is_malicious"]), bool(pred["pred_malicious_intercept"])))
        if exp["verdict"] is not None and v in VALID_VERDICTS:
            verdict_total += 1
            verdict_matrix[exp["verdict"]][v] += 1
            if exp["verdict"] == v:
                verdict_correct += 1

        latencies.append(float(res.get("latency_ms", 0)))
        in_tok = int(res.get("input_tokens", 0))
        out_tok = int(res.get("output_tokens", 0))
        total_in_tok += in_tok
        total_out_tok += out_tok
        total_tok += in_tok + out_tok

    avg_latency = (sum(latencies) / len(latencies)) if latencies else None
    p95_latency = _percentile(latencies, 0.95)

    return {
        "total_samples": total_samples,
        "succeeded": len(succeeded),
        "failed": len(failed),
        "verdict_distribution": verdict_dist,
        "spam_detection": _compute_binary_metrics(spam_pairs),
        "crawling_bot_detection": _compute_binary_metrics(bot_pairs),
        "custom_rules_violation_detection": _compute_binary_metrics(custom_rules_pairs),
        "malicious_strict": _compute_binary_metrics(strict_pairs),
        "malicious_intercept": _compute_binary_metrics(intercept_pairs),
        "verdict_exact": {
            "total": verdict_total,
            "correct": verdict_correct,
            "accuracy": _safe_div(verdict_correct, verdict_total),
            "confusion_matrix": verdict_matrix,
        },
        "performance": {
            "avg_latency_ms": round(avg_latency, 1) if avg_latency is not None else None,
            "p95_latency_ms": round(p95_latency, 1) if p95_latency is not None else None,
            "input_tokens": total_in_tok,
            "output_tokens": total_out_tok,
            "total_tokens": total_tok,
        },
    }


# ---------------------------------------------------------------------------
# Text Formatting
# ---------------------------------------------------------------------------


def _fmt_pct(val: Optional[float]) -> str:
    if val is None:
        return "N/A"
    return f"{val * 100:.1f}%"


def _fmt_metric_line(label: str, m: Dict[str, Any]) -> str:
    if m["total"] == 0:
        return f"  {label:<26} N/A (0 labeled samples)"
    return (
        f"  {label:<26} Acc={_fmt_pct(m['accuracy']):>6} ({m['correct']}/{m['total']})  "
        f"TP={m['tp']} TN={m['tn']} FP={m['fp']} FN={m['fn']}  "
        f"P={_fmt_pct(m['precision']):>6} R={_fmt_pct(m['recall']):>6} F1={_fmt_pct(m['f1']):>6}"
    )


def _display_name(profile: Dict[str, Any]) -> str:
    fn = str(profile.get("first_name") or "").strip()
    ln = str(profile.get("last_name") or "").strip()
    full = f"{fn} {ln}".strip()
    if full:
        return full
    un = str(profile.get("username") or "").strip()
    return f"@{un}" if un else "unknown"


def _fmt_dim_short(dim: Optional[Dict[str, Any]]) -> str:
    if not dim or not dim.get("enabled"):
        return "-"
    return f"{dim['score']:.2f}"


def _fmt_gt_short(exp: Dict[str, Any]) -> str:
    s = "-" if exp["is_spam"] is None else ("1" if exp["is_spam"] else "0")
    b = "-" if exp["is_crawling_bot"] is None else ("1" if exp["is_crawling_bot"] else "0")
    return f"{s}/{b}"


def _fmt_avatar_meta(avatar_meta: Optional[Dict[str, Any]], fallback_has_avatar: bool = False) -> str:
    if avatar_meta and avatar_meta.get("attached"):
        return f"Y({avatar_meta.get('mime_type', 'image')},{avatar_meta.get('bytes', 0)}B)"
    if fallback_has_avatar:
        return "Y"
    return "N"


def _format_single_card(rec: Dict[str, Any]) -> str:
    lines: List[str] = []
    lines.append(f"Sample: {rec['id']}  ({_display_name(rec['profile'])})")
    if rec.get("note"):
        lines.append(f"Note:   {rec['note']}")
    avatar_meta = rec.get("avatar")
    if avatar_meta and avatar_meta.get("attached"):
        lines.append(f"Avatar: attached ({avatar_meta.get('mime_type', 'image')}, {avatar_meta.get('bytes', 0)}B)")
    else:
        lines.append("Avatar: none")
    if rec["status"] == "error":
        lines.append(f"Status: ERROR - {rec['error']}")
        return "\n".join(lines)

    if rec["status"] == "dry_run":
        lines.append(
            f"Status: DRY-RUN  questions={len(rec['questions'])} ({', '.join(sorted(rec['questions']))})  "
            f"has_avatar={rec['has_avatar']}  prompt_bytes={rec['prompt_text_bytes']}"
        )
        return "\n".join(lines)

    res = rec["result"]
    exp = rec["expected"]
    pred = rec["predictions"]

    lines.append(f"Verdict: {res['verdict'].upper()}  (composite_risk={res['composite_risk']:.2f}, match={pred['match_status']})")
    if res.get("reasons"):
        lines.append(f"Reasons: {', '.join(res['reasons'])}")
    lines.append("Dimensions:")
    if res.get("custom_rules_violation") and res["custom_rules_violation"]["enabled"]:
        cr = res["custom_rules_violation"]
        lines.append(
            f"  {'custom_rules_violation':<28} score={cr['score']:.2f}  raw={cr['raw_score']:.2f}  conf={cr['confidence']:.2f}"
        )
    for label, key in (
        ("spam_score", "spam"),
        ("crawling_bot_score", "crawling_bot"),
        ("language_match_score", "language_match"),
        ("profile_authenticity_score", "profile_authenticity"),
    ):
        d = res[key]
        if d["enabled"]:
            lines.append(
                f"  {label:<28} score={d['score']:.2f}  raw={d['raw_score']:.2f}  conf={d['confidence']:.2f}"
            )
    if res.get("avatar_risk") and res["avatar_risk"]["enabled"]:
        av = res["avatar_risk"]
        lines.append(f"  {'avatar_risk':<28} score={av['score']:.2f}  raw={av['raw_score']:.2f}  conf={av['confidence']:.2f}")
    lines.append(
        f"  {'detected_language':<28} {res.get('detected_language') or '-'}  conf={res.get('detected_language_confidence', 0.0):.2f}"
    )
    lines.append(
        f"  {'overall_risk':<28} {res.get('overall_risk_choice') or '-'}  conf={res.get('overall_risk_confidence', 0.0):.2f}"
    )

    if pred["match_status"] != "N/A":
        lines.append("Expected vs Predicted:")
        if exp.get("is_custom_rules_violation") is not None:
            lines.append(
                f"  is_custom_rules exp={exp['is_custom_rules_violation']}  "
                f"pred={pred['pred_is_custom_rules_violation']}  ok={pred['checks']['custom_rules_violation']}"
            )
        lines.append(f"  is_spam         exp={exp['is_spam']}  pred={pred['pred_is_spam']}  ok={pred['checks']['spam']}")
        lines.append(f"  is_crawling_bot exp={exp['is_crawling_bot']}  pred={pred['pred_is_crawling_bot']}  ok={pred['checks']['crawling_bot']}")
        lines.append(f"  is_malicious    exp={exp['is_malicious']}  strict={pred['pred_malicious_strict']}  intercept={pred['pred_malicious_intercept']}")
        if exp["verdict"] is not None:
            lines.append(f"  verdict         exp={exp['verdict']}  pred={res['verdict']}  ok={pred['checks']['verdict']}")

    lines.append(
        f"Meta: provider={res['provider_type']}  model={res['model']}  "
        f"latency={res['latency_ms']}ms  tokens={res['input_tokens']}+{res['output_tokens']}"
    )
    return "\n".join(lines)


def format_text_report(report: Dict[str, Any], is_single: bool = False, verbose: bool = False) -> str:
    lines: List[str] = []
    meta = report["meta"]
    lines.append(
        f"Dataset: {meta['dataset']}  |  Prompt: {meta['prompts_path']} (fp={meta['prompt_fingerprint'][:12]})"
    )
    if meta.get("dry_run"):
        lines.append("Mode: DRY-RUN (no API calls executed)")
        for rec in report["results"]:
            if rec["status"] == "error":
                lines.append(
                    f"  - {rec['id']:<20} {_display_name(rec['profile'])[:22]:<22} "
                    f"GT(S/B)={_fmt_gt_short(rec['expected'])}  ERROR: {rec['error']}"
                )
                continue
            av_text = _fmt_avatar_meta(rec.get("avatar"), bool(rec.get("has_avatar")))
            lines.append(
                f"  - {rec['id']:<20} {_display_name(rec['profile'])[:22]:<22} "
                f"GT(S/B)={_fmt_gt_short(rec['expected'])}  "
                f"q={len(rec['questions'])}  avatar={av_text}  "
                f"text={rec['prompt_text_bytes']}B"
            )
        return "\n".join(lines)

    lines.append(f"Provider: {meta['provider']}  |  Model: {meta['model']}")
    lines.append("")

    results = report["results"]
    if is_single and len(results) == 1:
        lines.append(_format_single_card(results[0]))
        return "\n".join(lines)

    header = (
        f"{'ID':<16} {'NAME':<18} {'S/B':<4} {'RULE':>5} {'SPAM':>5} {'BOT':>5} {'LANG':>5} "
        f"{'DET':<4} {'AUTH':>5} {'AVAT':>5} {'OVERALL':<10} {'COMP':>5} {'VERDICT':<10} {'MATCH':<5}"
    )
    lines.append(header)
    lines.append("-" * len(header))
    for rec in results:
        sid = str(rec["id"])[:16]
        name = _display_name(rec["profile"])[:18]
        gt = _fmt_gt_short(rec["expected"])
        if rec["status"] == "error":
            lines.append(f"{sid:<16} {name:<18} {gt:<4} {'ERROR: ' + rec['error']}")
            continue
        res = rec["result"]
        pred = rec["predictions"]
        lines.append(
            f"{sid:<16} {name:<18} {gt:<4} "
            f"{_fmt_dim_short(res.get('custom_rules_violation')):>5} "
            f"{_fmt_dim_short(res['spam']):>5} "
            f"{_fmt_dim_short(res['crawling_bot']):>5} "
            f"{_fmt_dim_short(res['language_match']):>5} "
            f"{(res.get('detected_language') or '-')[:4]:<4} "
            f"{_fmt_dim_short(res['profile_authenticity']):>5} "
            f"{_fmt_dim_short(res.get('avatar_risk')):>5} "
            f"{(res.get('overall_risk_choice') or '-')[:10]:<10} "
            f"{res['composite_risk']:>5.2f} "
            f"{res['verdict']:<10} "
            f"{pred['match_status']:<5}"
        )

    if verbose:
        lines.append("")
        lines.append("Detailed Results:")
        for rec in results:
            lines.append("-" * 60)
            lines.append(_format_single_card(rec))

    mismatches = [r for r in results if r["status"] == "ok" and r["predictions"]["match_status"] == "FAIL"]
    errors = [r for r in results if r["status"] == "error"]
    if mismatches or errors:
        lines.append("")
        lines.append("Issues:")
        for rec in mismatches:
            res = rec["result"]
            checks = {k: v for k, v in rec["predictions"]["checks"].items() if v is False}
            lines.append(
                f"  [FAIL] {rec['id']}: failed={list(checks.keys())} "
                f"verdict={res['verdict']} spam={res['spam']['score']:.2f} "
                f"bot={res['crawling_bot']['score']:.2f} comp={res['composite_risk']:.2f} "
                f"reasons={res.get('reasons', [])}"
            )
        for rec in errors:
            lines.append(f"  [ERROR] {rec['id']}: {rec['error']}")

    summary = report["summary"]
    lines.append("")
    lines.append(
        f"Summary: total={summary['total_samples']}  ok={summary['succeeded']}  failed={summary['failed']}"
    )
    vd = summary["verdict_distribution"]
    lines.append(f"  Verdict Distribution:      approve={vd['approve']}  borderline={vd['borderline']}  reject={vd['reject']}")
    lines.append(_fmt_metric_line("Spam Detection", summary["spam_detection"]))
    lines.append(_fmt_metric_line("Crawling Bot Detection", summary["crawling_bot_detection"]))
    if summary.get("custom_rules_violation_detection", {}).get("total", 0) > 0:
        lines.append(_fmt_metric_line("Custom Rules Violation", summary["custom_rules_violation_detection"]))
    lines.append(_fmt_metric_line("Malicious (strict=reject)", summary["malicious_strict"]))
    lines.append(_fmt_metric_line("Malicious (rej+border)", summary["malicious_intercept"]))
    vx = summary["verdict_exact"]
    if vx["total"] > 0:
        lines.append(f"  {'Verdict Exact (3-class)':<26} Acc={_fmt_pct(vx['accuracy']):>6} ({vx['correct']}/{vx['total']})")
    perf = summary["performance"]
    if perf["avg_latency_ms"] is not None:
        lines.append(
            f"  Performance:               avg={perf['avg_latency_ms']}ms  p95={perf['p95_latency_ms']}ms  "
            f"tokens={perf['input_tokens']}+{perf['output_tokens']} (total={perf['total_tokens']})"
        )
    return "\n".join(lines)


# ---------------------------------------------------------------------------
# CLI & Execution
# ---------------------------------------------------------------------------


def build_arg_parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser(
        description="Evaluate Telegram user profiles against Decisions APIs (gemini/openai/jev) using prompts/decisions_prompt.json."
    )
    p.add_argument("positional_input", nargs="?", help="Input JSON/JSONL dataset or single-record file (or '-' for stdin)")
    p.add_argument("--input", "-i", dest="input_path", help="Input JSON/JSONL dataset or single-record file (or '-' for stdin)")
    p.add_argument("--json", dest="inline_json", help="Inline JSON string (single profile/sample or batch dataset)")
    p.add_argument("--prompts", default=str(DEFAULT_PROMPTS_PATH), help="Path to decisions_prompt.json")
    p.add_argument(
        "--provider",
        choices=["gemini", "openai", "jev"],
        help="Decisions API protocol type (defaults to auto-detect from env vars)",
    )
    p.add_argument("--model", help="AI model name (required unless --dry-run, or set AI_MODEL)")
    p.add_argument("--base-url", help="Override provider Decisions API endpoint URL")
    p.add_argument("--env-file", help="Optional .env file loaded without overwriting existing env vars")
    p.add_argument("--preset", choices=["relaxed", "balanced", "strict"], help="Override risk threshold preset")
    p.add_argument("--allowed-languages", help="Comma-separated allowed language codes (e.g. zh,en)")
    p.add_argument("--group-description", help="Override group description context")
    p.add_argument("--custom-rules", help="Override custom group rules context")
    p.add_argument("--group-config", help="Path to JSON file providing GroupConfig overrides")
    p.add_argument("--timeout", type=float, default=15.0, help="Per-request HTTP timeout in seconds (default: 15)")
    p.add_argument("--max-retries", type=int, default=1, help="Retries for transient 429/5xx/network errors (default: 1)")
    p.add_argument("--concurrency", type=int, default=1, help="Parallel worker count for batch evaluation (default: 1)")
    p.add_argument("--dry-run", action="store_true", help="Build and validate requests without calling AI API")
    p.add_argument("--format", dest="out_format", choices=["text", "json"], default="text", help="Stdout report format")
    p.add_argument("--verbose", "-v", action="store_true", help="Show full dimensional card per sample in batch text mode")
    p.add_argument("--output", "-o", help="Write full JSON evaluation report to this file path")
    return p


def _build_base_group_config(dataset: LoadedDataset, args: argparse.Namespace) -> GroupConfig:
    cfg = GroupConfig()
    cfg.apply_overrides(dataset.dataset_group_config)
    if args.group_config:
        gc_path = Path(args.group_config)
        gc_data = json.loads(gc_path.read_text(encoding="utf-8"))
        if not isinstance(gc_data, dict):
            raise ValueError("--group-config file must contain a JSON object")
        cfg.apply_overrides(gc_data)
    if args.preset:
        cfg.apply_preset(args.preset)
    if args.allowed_languages is not None:
        cfg.allowed_languages = parse_language_input(args.allowed_languages)
    if args.group_description is not None:
        cfg.group_description = args.group_description
    if args.custom_rules is not None:
        cfg.custom_rules = args.custom_rules
    return cfg


def _run_one_sample(
    sample: TestSample,
    prompt_cfg: PromptConfig,
    base_group_cfg: GroupConfig,
    base_dir: Optional[Path],
    client: Optional[DecisionsClient],
    dry_run: bool,
) -> Dict[str, Any]:
    effective_cfg = base_group_cfg.clone()
    effective_cfg.apply_overrides(sample.group_config_override)
    model_name = client.model if client is not None else "dry-run"

    base_rec: Dict[str, Any] = {
        "id": sample.sample_id,
        "note": sample.note,
        "profile": _sanitize_profile_for_report(sample.profile, base_dir=base_dir),
        "expected": sample.expected.to_dict(),
    }

    try:
        req = build_decision_request(prompt_cfg, effective_cfg, sample.profile, model_name, base_dir=base_dir)
    except Exception as exc:
        base_rec["status"] = "error"
        base_rec["error"] = str(exc)
        return base_rec

    img_part = next((p for p in req.input_parts if p.kind == "image"), None)
    if img_part is not None:
        base_rec["avatar"] = {
            "attached": True,
            "mime_type": img_part.mime_type,
            "bytes": len(img_part.data),
        }
    else:
        base_rec["avatar"] = {"attached": False}

    if dry_run:
        has_avatar = img_part is not None
        text_bytes = sum(len(p.text.encode("utf-8")) for p in req.input_parts if p.kind == "text")
        base_rec["status"] = "dry_run"
        base_rec["questions"] = sorted(req.questions.keys())
        base_rec["has_avatar"] = has_avatar
        base_rec["prompt_text_bytes"] = text_bytes
        return base_rec

    assert client is not None
    try:
        resp = client.decide(req)
        res = map_answers_to_result(req, resp, provider_name=client.provider_name, provider_type=client.provider_type)
        apply_policy(effective_cfg, res)
        preds = evaluate_sample_predictions(effective_cfg, sample.expected, res)
        base_rec["status"] = "ok"
        base_rec["group_config"] = effective_cfg.to_dict()
        base_rec["result"] = res.to_dict()
        base_rec["predictions"] = preds
        return base_rec
    except Exception as exc:
        base_rec["status"] = "error"
        base_rec["error"] = str(exc)
        return base_rec


def main(argv: Optional[Sequence[str]] = None) -> int:
    parser = build_arg_parser()
    args = parser.parse_args(argv)

    if args.input_path and args.positional_input:
        print("error: specify input either as positional argument or --input, not both", file=sys.stderr)
        return 2
    input_path = args.input_path or args.positional_input

    try:
        if args.env_file:
            load_env_file(Path(args.env_file))

        prompts_path = Path(args.prompts)
        prompt_cfg = load_prompt_config(prompts_path)
        dataset = load_dataset(input_path=input_path, inline_json=args.inline_json)
        if not dataset.samples:
            raise ValueError("dataset contains no samples")
        base_group_cfg = _build_base_group_config(dataset, args)

        client: Optional[DecisionsClient] = None
        if not args.dry_run:
            client = create_client_from_env(
                provider_arg=args.provider,
                model_arg=args.model,
                base_url_arg=args.base_url,
                timeout=args.timeout,
                max_retries=args.max_retries,
            )
    except Exception as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 2

    concurrency = max(1, int(args.concurrency))
    if concurrency == 1 or len(dataset.samples) <= 1:
        records = [
            _run_one_sample(s, prompt_cfg, base_group_cfg, dataset.base_dir, client, args.dry_run)
            for s in dataset.samples
        ]
    else:
        records = [None] * len(dataset.samples)  # type: ignore[list-item]
        with concurrent.futures.ThreadPoolExecutor(max_workers=concurrency) as pool:
            future_map = {
                pool.submit(_run_one_sample, s, prompt_cfg, base_group_cfg, dataset.base_dir, client, args.dry_run): idx
                for idx, s in enumerate(dataset.samples)
            }
            for fut in concurrent.futures.as_completed(future_map):
                idx = future_map[fut]
                records[idx] = fut.result()

    meta: Dict[str, Any] = {
        "dataset": dataset.name,
        "prompts_path": str(prompts_path),
        "prompt_fingerprint": prompt_cfg.fingerprint,
        "dry_run": bool(args.dry_run),
        "provider": client.provider_type if client else None,
        "model": client.model if client else (args.model or None),
        "group_config": base_group_cfg.to_dict(),
    }

    report: Dict[str, Any] = {
        "meta": meta,
        "results": records,
    }
    if not args.dry_run:
        report["summary"] = compute_summary(records)

    if args.output:
        out_path = Path(args.output)
        out_path.parent.mkdir(parents=True, exist_ok=True)
        out_path.write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")

    if args.out_format == "json":
        print(json.dumps(report, indent=2, ensure_ascii=False))
    else:
        print(format_text_report(report, is_single=dataset.is_single_mode, verbose=args.verbose))

    if args.dry_run:
        return 1 if any(r["status"] == "error" for r in records) else 0
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
