#!/usr/bin/env python3
"""Generate Russian IT-term synthetic speech with Piper TTS.

Every phrase is synthesized from a spoken form (e.g. "докер") while the
transcript label keeps the original spelling ("Docker"), so the ASR model
learns how Russian-spoken IT terms map to Latin-script text.
"""

from __future__ import annotations

import argparse
import json
import math
import random
import re
import shutil
from pathlib import Path

import numpy as np
import soundfile as sf
from huggingface_hub import hf_hub_download
from piper_tts import PiperVoice, SynthesisConfig
from scipy.signal import resample_poly

ROOT = Path(__file__).resolve().parents[1]
DATA_DIR = ROOT / "data"
AUDIO_DIR = DATA_DIR / "audio" / "synthetic_it"
MANIFEST_DIR = DATA_DIR / "manifests"
MANIFEST_PATH = MANIFEST_DIR / "train_synthetic_it.jsonl"
VOICES_DIR = DATA_DIR / "piper" / "voices"

SAMPLE_RATE = 16000
VOICE_REPO = "rhasspy/piper-voices"
VOICE_REVISION = "b35e8d70c72a6e090b48d2886a80bce91d8a9593"
VOICES = ("irina", "dmitri", "denis", "ruslan")

# (transcript label, Russian-spoken form fed to Piper)
TERMS: list[tuple[str, str]] = [
    ("Docker", "докер"),
    ("docker-compose", "докер компоуз"),
    ("Kubernetes", "кубернетес"),
    ("Linux", "линукс"),
    ("Ubuntu", "убунту"),
    ("Debian", "дебиан"),
    ("Windows", "виндовс"),
    ("macOS", "мак ос"),
    ("SSH", "эс эс эйч"),
    ("API", "эй пи ай"),
    ("REST API", "рест эй пи ай"),
    ("Python", "пайтон"),
    ("Java", "джава"),
    ("JavaScript", "джава скрипт"),
    ("TypeScript", "тайп скрипт"),
    ("Go", "го"),
    ("Rust", "раст"),
    ("C++", "си плюс плюс"),
    ("SQL", "эс кью эл"),
    ("PostgreSQL", "постгрес"),
    ("MySQL", "май эс кью эл"),
    ("MongoDB", "монго дэ би"),
    ("Redis", "редис"),
    ("Nginx", "энжинкс"),
    ("Apache", "апач"),
    ("Kafka", "кафка"),
    ("RabbitMQ", "рэббит эм кью"),
    ("Git", "гит"),
    ("GitHub", "гитхаб"),
    ("GitLab", "гитлаб"),
    ("CI/CD", "си ай си ди"),
    ("Jenkins", "дженкинс"),
    ("Ansible", "ансибл"),
    ("Terraform", "терраформ"),
    ("Prometheus", "прометеус"),
    ("Grafana", "графана"),
    ("Elasticsearch", "эластик серч"),
    ("Kibana", "кибана"),
    ("AWS", "эй дабл ю эс"),
    ("Azure", "ажур"),
    ("Google Cloud", "гугл клауд"),
    ("S3", "эс три"),
    ("EC2", "и си ту"),
    ("VPN", "вэ пэ эн"),
    ("DNS", "дэ эн эс"),
    ("HTTP", "эйч ти ти пи"),
    ("HTTPS", "эйч ти ти пи эс"),
    ("JSON", "джейсон"),
    ("YAML", "ямл"),
    ("gRPC", "джи ар пи си"),
    ("GraphQL", "граф кью эл"),
    ("TensorFlow", "тензорфлоу"),
    ("PyTorch", "пайторч"),
    ("CUDA", "куда"),
    ("GPU", "джи пи ю"),
    ("CPU", "си пи ю"),
    ("Jira", "джира"),
    ("Confluence", "конфлюенс"),
    ("Slack", "слэк"),
    ("Telegram", "телеграм"),
    ("ChatGPT", "чат джи пи ти"),
    ("YouTube", "ютуб"),
    ("OpenAI", "опен эй ай"),
    ("React", "реакт"),
    ("Vue", "вью"),
    ("Angular", "ангуляр"),
    ("Node.js", "ноуд джей эс"),
    ("Django", "джанго"),
    ("Flask", "фласк"),
    ("FastAPI", "фаст эй пи ай"),
    ("Spring", "спринг"),
    ("Kotlin", "котлин"),
    ("Swift", "свифт"),
    ("Android", "андроид"),
    ("iOS", "ай ос"),
    ("DevOps", "девопс"),
    ("MVP", "эм вэ пи"),
    ("UI/UX", "ю ай ю экс"),
    ("CRUD", "круд"),
    ("JWT", "джей дабл ю ти"),
    ("OAuth", "о о с"),
]

SINGLE_TEMPLATES = [
    "Мы используем {t} в этом проекте.",
    "В нашей команде активно используют {t}.",
    "Настрой {t} на новом сервере.",
    "Проверь {t} перед деплоем.",
    "Недавно мы перешли на {t}.",
    "В документации подробно описано, как работает {t}.",
    "Давай обсудим {t} на следующем созвоне.",
    "Я добавил {t} в наш пайплайн.",
    "Для этого сервиса мы выбрали {t}.",
    "Он хорошо знает {t} и часто помогает команде.",
    "Установи {t} и запусти тесты.",
    "Этот инструмент называется {t}.",
    "Мы сравнили {t} с прошлым решением.",
    "Что нового появилось в {t}?",
    "Кто отвечает за {t} в вашей команде?",
    "Без {t} проект не запустится.",
    "Клиент попросил добавить {t} в продукт.",
    "Попробуй настроить {t} через терминал.",
    "Наш сервис работает на {t}.",
    "Разработчики каждый день используют {t}.",
    "Нужно изучить {t} до конца недели.",
    "Мы обсудили {t} с командой и всё решили.",
    "Для интеграции нам понадобится {t}.",
    "Вчера на конференции много говорили про {t}.",
    "Для этой задачи нужен {t}.",
    "Ты уже настроил {t} на стенде?",
    "Давай посмотрим, как {t} работает под нагрузкой.",
    "Мы решили проверить {t} на продакшене.",
    "В новом релизе улучшили поддержку {t}.",
    "Он рассказал, почему выбрал {t}.",
    "Добавь {t} в список зависимостей.",
    "Тебе нужно установить {t} перед первым запуском.",
    "Компания планирует внедрить {t} в следующем квартале.",
    "После обновления {t} работает неправильно.",
    "Инженер быстро освоил {t}.",
    "На собеседовании часто спрашивают про {t}.",
    "Мы хотим автоматизировать {t}.",
    "В логах ошибка, проверь {t}.",
    "Новички обычно сначала изучают {t}.",
    "Сегодня на встрече обсуждали {t}.",
]

DOUBLE_TEMPLATES = [
    "Мы используем {a} и {b} в одном проекте.",
    "Сначала настроим {a}, а потом проверим {b}.",
    "В этом сервисе вместе работают {a} и {b}.",
    "Нужно установить {a} и {b} на новый сервер.",
    "Расскажи про {a} и {b} на созвоне.",
    "Мы сравнили {a} и {b} по скорости и удобству.",
    "Проверь {a}, потом добавь {b} в конфигурацию.",
    "Наш стек включает {a} и {b}.",
    "Команда уже освоила {a} и {b}.",
    "В статье подробно описаны {a} и {b}.",
    "Сегодня мы обсудим {a}, а завтра поговорим про {b}.",
    "Для этого пайплайна нужны {a} и {b}.",
]


def normalize_text(text: str) -> str:
    return re.sub(r"\s+", " ", text).strip()


def ensure_voice(voice: str, voices_dir: Path) -> tuple[Path, Path]:
    """Download a Piper voice into the project-local data directory."""
    voices_dir.mkdir(parents=True, exist_ok=True)
    stem = f"ru_RU-{voice}-medium"
    model_path = voices_dir / f"{stem}.onnx"
    config_path = voices_dir / f"{stem}.onnx.json"
    remote_stem = f"ru/ru_RU/{voice}/medium/{stem}"
    for remote, local in (
        (f"{remote_stem}.onnx", model_path),
        (f"{remote_stem}.onnx.json", config_path),
    ):
        if local.exists():
            continue
        cached = Path(
            hf_hub_download(
                VOICE_REPO,
                remote,
                revision=VOICE_REVISION,
            )
        )
        tmp = local.with_suffix(local.suffix + ".tmp")
        shutil.copyfile(cached, tmp)
        tmp.replace(local)
    return model_path, config_path


def resample_to_16k(audio: np.ndarray, sample_rate: int) -> np.ndarray:
    if sample_rate == SAMPLE_RATE:
        return audio.astype(np.float32)
    divisor = math.gcd(sample_rate, SAMPLE_RATE)
    return resample_poly(
        audio,
        up=SAMPLE_RATE // divisor,
        down=sample_rate // divisor,
    ).astype(np.float32)


def build_phrases(count: int, seed: int) -> list[tuple[str, str]]:
    """Return (spoken_text, transcript_text) pairs with balanced term coverage."""
    rng = random.Random(seed)
    term_bag: list[int] = []
    phrase_terms: list[tuple[int, int | None]] = []
    while len(phrase_terms) < count:
        if not term_bag:
            term_bag = list(range(len(TERMS)))
            rng.shuffle(term_bag)
        first = term_bag.pop()
        second = None
        if rng.random() < 0.25:
            if not term_bag:
                term_bag = list(range(len(TERMS)))
                rng.shuffle(term_bag)
            second = term_bag.pop()
            if second == first:
                term_bag.append(second)
                second = None
        phrase_terms.append((first, second))

    phrases: list[tuple[str, str]] = []
    for first, second in phrase_terms:
        label_a, spoken_a = TERMS[first]
        if second is None:
            template = rng.choice(SINGLE_TEMPLATES)
            spoken = template.format(t=spoken_a)
            transcript = template.format(t=label_a)
        else:
            label_b, spoken_b = TERMS[second]
            template = rng.choice(DOUBLE_TEMPLATES)
            spoken = template.format(a=spoken_a, b=spoken_b)
            transcript = template.format(a=label_a, b=label_b)
        phrases.append((normalize_text(spoken), normalize_text(transcript)))
    return phrases


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--num-utterances", type=int, default=1500)
    parser.add_argument("--seed", type=int, default=20261229)
    parser.add_argument("--voices-dir", type=Path, default=VOICES_DIR)
    parser.add_argument(
        "--voices",
        default=",".join(VOICES),
        help="comma-separated Piper ru_RU voices under ru/ru_RU/<voice>/medium",
    )
    parser.add_argument("--force", action="store_true")
    args = parser.parse_args()
    if args.num_utterances < 1:
        parser.error("--num-utterances must be positive")

    voices = [v.strip() for v in args.voices.split(",") if v.strip()]
    if not voices:
        parser.error("at least one voice is required")

    if MANIFEST_PATH.exists() and not args.force:
        print(
            f"{MANIFEST_PATH.relative_to(ROOT)} already exists; "
            "pass --force or clean generated data to regenerate",
            flush=True,
        )
        return
    if args.force and AUDIO_DIR.exists():
        shutil.rmtree(AUDIO_DIR)
    AUDIO_DIR.mkdir(parents=True, exist_ok=True)
    MANIFEST_DIR.mkdir(parents=True, exist_ok=True)

    voice_paths = {voice: ensure_voice(voice, args.voices_dir) for voice in voices}
    models: dict[str, PiperVoice] = {}
    for voice, (model_path, _config_path) in voice_paths.items():
        print(f"Loading Piper voice: {voice}", flush=True)
        models[voice] = PiperVoice.load(str(model_path))

    phrases = build_phrases(args.num_utterances, args.seed)
    rng = random.Random(args.seed + 1)
    rows: list[dict[str, object]] = []
    total_duration = 0.0
    for index, (spoken, transcript) in enumerate(phrases, 1):
        voice = voices[(index - 1) % len(voices)]
        config = SynthesisConfig(
            length_scale=round(rng.uniform(0.9, 1.1), 3),
            noise_scale=round(rng.uniform(0.5, 0.75), 3),
            noise_w_scale=round(rng.uniform(0.6, 0.9), 3),
        )
        chunks = list(models[voice].synthesize(spoken, config))
        if not chunks:
            raise RuntimeError(f"Piper produced no audio for: {spoken}")
        sample_rate = chunks[0].sample_rate
        audio = np.concatenate([chunk.audio_float_array for chunk in chunks])
        audio = resample_to_16k(audio, sample_rate)
        peak = float(np.max(np.abs(audio))) if audio.size else 0.0
        if peak > 0:
            audio = audio * (0.95 / peak)
        audio = np.clip(audio, -1.0, 1.0)
        clip_name = f"synthetic_it_{index:05d}.wav"
        clip_path = AUDIO_DIR / clip_name
        sf.write(clip_path, audio, SAMPLE_RATE, subtype="PCM_16")
        duration = len(audio) / SAMPLE_RATE
        total_duration += duration
        rows.append(
            {
                "audio": f"../audio/synthetic_it/{clip_name}",
                "text": transcript,
                "id": f"synthetic-it-{index:05d}",
            }
        )
        if index % 100 == 0 or index == len(phrases):
            print(
                f"synthesized {index}/{len(phrases)} clips "
                f"({total_duration / 3600:.2f} h)",
                flush=True,
            )

    with MANIFEST_PATH.open("w", encoding="utf-8") as handle:
        for row in rows:
            handle.write(json.dumps(row, ensure_ascii=False) + "\n")

    stats_path = MANIFEST_DIR / "stats.json"
    stats: dict[str, object] = {}
    if stats_path.exists():
        try:
            stats = json.loads(stats_path.read_text(encoding="utf-8"))
        except json.JSONDecodeError:
            stats = {}
    stats["train_synthetic_it"] = {
        "rows": len(rows),
        "audio_files": len(rows),
        "hours": round(total_duration / 3600, 4),
    }
    stats_path.write_text(
        json.dumps(stats, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
    )
    print(
        f"train_synthetic_it: {len(rows)} rows, {total_duration / 3600:.2f} h "
        f"-> {MANIFEST_PATH.relative_to(ROOT)}",
        flush=True,
    )


if __name__ == "__main__":
    main()
