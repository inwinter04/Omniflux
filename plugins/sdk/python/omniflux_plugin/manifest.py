"""Omniflux 插件清单声明类型。"""

import re
from dataclasses import dataclass, field
from typing import Any, Union


EXTENSION_POINTS = {"pre_chat", "post_chat", "guardrail", "route", "audit"}
UI_EXTENSION_TYPES = {"page", "panel", "form", "table", "action", "menu"}
LocalizedText = Union[str, dict[str, str]]
_LOCALE_TAG = re.compile(r"^[a-zA-Z]{2,3}(?:-[a-zA-Z0-9]{2,8})*$")


@dataclass
class Permission:
    name: str
    description: str = ""


@dataclass
class Runtime:
    type: str
    entrypoint: str
    start_timeout_seconds: int
    invoke_timeout_seconds: int
    args: list[str] = field(default_factory=list)
    env: dict[str, str] = field(default_factory=dict)


@dataclass
class UIExtension:
    type: str
    slot: str
    title: LocalizedText
    component: str
    description: LocalizedText = ""
    props: dict[str, Any] = field(default_factory=dict)
    order: int = 0


@dataclass
class Manifest:
    name: str
    version: str
    runtime: Runtime
    permissions: list[Permission] = field(default_factory=list)
    extension_points: list[str] = field(default_factory=list)
    ui_extensions: list[UIExtension] = field(default_factory=list)

    def validate(self) -> None:
        if self.runtime.type not in {"binary", "jar"}:
            raise ValueError("runtime.type must be binary or jar")
        for point in self.extension_points:
            if point not in EXTENSION_POINTS:
                raise ValueError(f"unsupported extension point: {point}")
        for extension in self.ui_extensions:
            if extension.type not in UI_EXTENSION_TYPES:
                raise ValueError(f"unsupported UI extension type: {extension.type}")
            _validate_localized_text(extension.title, "ui_extensions.title")
            if extension.description:
                _validate_localized_text(extension.description, "ui_extensions.description")


def _validate_localized_text(value: LocalizedText, field: str) -> None:
    if isinstance(value, str):
        if not value.strip():
            raise ValueError(f"{field} default must not be empty")
        return

    if not isinstance(value, dict):
        raise ValueError(f"{field} must be a string or a localized object")
    default = value.get("default")
    if not isinstance(default, str) or not default.strip():
        raise ValueError(f"{field} default must be a non-empty string")
    for locale, text in value.items():
        if locale == "default":
            continue
        if not isinstance(locale, str) or not _LOCALE_TAG.fullmatch(locale):
            raise ValueError(f"{field} locale is invalid: {locale}")
        if not isinstance(text, str) or not text.strip():
            raise ValueError(f"{field} locale {locale} must be a non-empty string")
