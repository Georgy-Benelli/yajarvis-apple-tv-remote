"""Authenticated LAN adapter for pyatv 0.10.x. Runs under its own systemd user."""
import asyncio
import hashlib
import hmac
import ipaddress
import json
import logging
import os
import re
import socket
import struct
import time
import traceback
from pathlib import Path
from urllib.parse import quote, urlencode
from urllib.request import Request, urlopen

import pyatv
from aiohttp import web
from pyatv.const import Protocol, __version__ as pyatv_version
from pyatv.exceptions import BlockedStateError
from pyatv.support import shield
from enrollment import Enrollment, EnrollmentError

STATE = Path(os.environ.get("STATE_DIRECTORY", "."))
KEY = bytes.fromhex(os.environ["ATV_KEY_HEX"])
REMOTE = os.environ["ATV_STATION_IP"]
ACTIONS = {"play", "pause", "play_pause", "home", "menu", "up", "down", "left", "right",
           "select", "next", "previous", "volume_up", "volume_down"}
logging.getLogger("pyatv").setLevel(logging.CRITICAL)


class UserError(Exception):
    pass


def enable_tv_remote_session():
    # Companion in 0.10.3 starts a transport session but omits the TV remote
    # negotiation. Some tvOS versions then silently drop the app list request.
    if pyatv_version != "0.10.3":
        return
    from pyatv.protocols.companion.api import CompanionAPI

    start_session = CompanionAPI._session_start

    async def start_remote_session(api):
        await start_session(api)
        await api._send_command("TVRCSessionStart", {"ProtocolVersionKey": "1.2"})

    CompanionAPI._session_start = start_remote_session
    launch_app = CompanionAPI.launch_app

    async def launch_video_or_app(api, target):
        if re.fullmatch(r"youtube://watch/[A-Za-z0-9_-]{11}", target):
            reply = await api._send_command("_launchApp", {"_urlS": target})
            if reply.get("_ec") or reply.get("_em"):
                raise UserError("Apple TV отклонила ссылку YouTube.")
        else:
            await launch_app(api, target)

    CompanionAPI.launch_app = launch_video_or_app


def youtube_data(path):
    req = Request("https://www.youtube.com" + path,
                  headers={"User-Agent": "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36",
                           "Accept-Language": "ru-RU,ru;q=0.9"})
    with urlopen(req, timeout=5) as response:
        page = response.read(4 << 20).decode("utf-8")
    marker = re.search(r"var ytInitialData\s*=\s*", page)
    if not marker:
        raise UserError("YouTube не вернул данные страницы.")
    return json.JSONDecoder().raw_decode(page[marker.end():])[0]


def channel_name(text):
    return " ".join(re.findall(r"[^\W_]+", text.casefold().replace("ё", "е")))


def matches_genitive(query, title):
    # Compare each word with forms of the actual channel title returned by YouTube.
    words = title.split()
    spoken = query.split()
    if len(words) < 2 or len(words) != len(spoken):
        return False
    for word, heard in zip(words, spoken):
        if word == heard:
            continue
        if not re.fullmatch(r"[а-я]{3,}", word):
            return False
        if word.endswith(("ский", "цкий", "ый", "ой")):
            form = word[:-2] + "ого"
        elif word.endswith(("й", "ь")):
            form = word[:-1] + "я"
        elif word.endswith("а"):
            form = word[:-1] + ("и" if word[-2] in "гкхжчшщ" else "ы")
        elif word.endswith("я"):
            form = word[:-1] + "и"
        else:
            form = word + "а"
        if heard != form:
            return False
    return True


def find_channel(query, data):
    sections = (data.get("contents", {}).get("twoColumnSearchResultsRenderer", {}).get("primaryContents", {})
                .get("sectionListRenderer", {}).get("contents", []))
    exact = {}
    inflected = {}
    normalized = channel_name(query)
    suggestions = []
    for section in sections:
        for item in section.get("itemSectionRenderer", {}).get("contents", []):
            channel = item.get("channelRenderer", {})
            ident = channel.get("channelId", "")
            if not re.fullmatch(r"UC[0-9A-Za-z_-]{22}", ident):
                continue
            title = channel.get("title", {}).get("simpleText", "")
            handle = channel.get("subscriberCountText", {}).get("simpleText", "")
            if title and title not in suggestions:
                suggestions.append(title)
            canonical = channel_name(title)
            if normalized == canonical or query.casefold() == handle.lstrip("@").casefold():
                matches = exact
            elif matches_genitive(normalized, canonical):
                matches = inflected
            else:
                continue
            matches[ident] = any(b.get("metadataBadgeRenderer", {}).get("style") in
                                   {"BADGE_STYLE_TYPE_VERIFIED", "BADGE_STYLE_TYPE_VERIFIED_ARTIST"}
                                   for b in channel.get("ownerBadges", []))
    exact = exact or inflected
    if len(exact) == 1:
        return "/channel/" + next(iter(exact))
    verified = [ident for ident, badge in exact.items() if badge]
    if len(verified) == 1:
        return "/channel/" + verified[0]
    if len(exact) > 1:
        raise UserError("У нескольких каналов такое имя. Уточните @ник нужного канала.")
    if suggestions:
        raise UserError("Какой канал вы имеете в виду? В поиске есть " + ", ".join(suggestions[:3]) + ".")
    raise UserError("YouTube не нашёл канал по этому названию.")


def channel_path(name):
    if not isinstance(name, str):
        raise UserError("Назовите канал YouTube.")
    name = " ".join(name.split())
    if not re.fullmatch(r"@?[\w][\w .&'’!-]{0,99}", name):
        raise UserError("Назовите канал YouTube.")
    if name.startswith("@"):
        if not re.fullmatch(r"@[\w.-]{1,30}", name):
            raise UserError("Проверьте написание @ника.")
        return "/@" + quote(name[1:], safe="")
    spoken = name.casefold()
    if spoken in {"вилсаком", "вилсакома", "вильсаком", "вильсакома", "wylsacom"}:
        return "/channel/UCt7sv-NKh44rHAEb-qCCxvA"
    if re.fullmatch(r"[дт]ро[ий]дера?", spoken):
        name = "Droider"
    data = youtube_data("/results?" + urlencode({"search_query": name, "sp": "EgIQAg==", "hl": "ru"}))
    return find_channel(name, data)


def newest_upload(data, path):
    metadata = data.get("metadata", {}).get("channelMetadataRenderer", {})
    if not metadata.get("externalId") or (path.startswith("/channel/") and
            path.split("/")[-1] != metadata["externalId"]):
        raise UserError("Не удалось подтвердить канал YouTube.")
    tabs = data.get("contents", {}).get("twoColumnBrowseResultsRenderer", {}).get("tabs", [])
    for item in tabs:
        tab = item.get("tabRenderer", {})
        endpoint = tab.get("endpoint", {}).get("commandMetadata", {}).get("webCommandMetadata", {})
        if not tab.get("selected") or not endpoint.get("url", "").rstrip("/").endswith("/videos"):
            continue
        grid = tab.get("content", {}).get("richGridRenderer", {})
        chips = grid.get("header", {}).get("chipBarViewModel", {}).get("chips", [])
        if chips and not any(c.get("chipViewModel", {}).get("selected") and
                             c["chipViewModel"].get("text") in ("Новые", "Latest") for c in chips):
            raise UserError("Не удалось подтвердить сортировку по новизне.")
        for row in grid.get("contents", []):
            content = row.get("richItemRenderer", {}).get("content", {})
            video = content.get("lockupViewModel", {})
            if video.get("contentType") == "LOCKUP_CONTENT_TYPE_VIDEO":
                ident = video.get("contentId", "")
                title = video.get("metadata", {}).get("lockupMetadataViewModel", {}).get("title", {}).get("content")
            else:
                video = content.get("videoRenderer", {})
                ident = video.get("videoId", "")
                title = "".join(r.get("text", "") for r in video.get("title", {}).get("runs", []))
            if re.fullmatch(r"[A-Za-z0-9_-]{11}", ident) and title:
                return ident, title
    raise UserError("На вкладке «Видео» канала не найден выпуск.")


def latest_video(channel):
    try:
        path = channel_path(channel)
        return newest_upload(youtube_data(path + "/videos?hl=ru"), path)
    except (OSError, ValueError) as err:
        raise UserError("Не удалось получить свежий выпуск с YouTube.") from err


def app_choices(installed):
    """Give apps with identical display names stable, spoken selection numbers."""
    from collections import Counter
    apps = sorted((a for a in installed if a.identifier),
                  key=lambda a: ((a.name or a.identifier).casefold(), a.identifier))
    totals = Counter((a.name or a.identifier).casefold() for a in apps)
    seen = Counter()
    choices = []
    for app in apps:
        name = app.name or app.identifier
        key = name.casefold()
        seen[key] += 1
        label = "{} — вариант {}".format(name, seen[key]) if totals[key] > 1 else name
        choices.append({"id": app.identifier, "name": label, "title": name})
    return choices


def requested_app(apps, text):
    query = " ".join(str(text).casefold().strip(" .,!?").split())
    for app in apps:
        if app["id"].casefold() == query:
            return app
    exact = [a for a in apps if a["title"].casefold() == query]
    if len(exact) == 1:
        return exact[0]
    which = re.search(r" (?:вариант )?([1-9][0-9]*|первый|второй|первый вариант|второй вариант)$", query)
    if which:
        base = query[:which.start()].strip(" ,—-")
    else:
        base = query
    aliases = {"элиза": "eliza", "элиза хаб": "eliza hub", "elisa": "eliza",
               "элиса": "eliza", "ютуб": "youtube", "ютьюб": "youtube"}
    base = aliases.get(base, base)
    matches = [a for a in apps if a["title"].casefold() == base]
    if not matches and base:
        matches = [a for a in apps if base in a["title"].casefold()]
    if which and matches:
        choice = which[1]
        n = choice if choice.isdigit() else ("1" if choice.startswith("первый") else "2")
        matches = [a for a in matches if a["name"] == a["title"] + " — вариант " + str(n)]
    if not matches:
        raise UserError("Приложение не найдено. Скажите «Покажи список приложений приставки».")
    if len(matches) > 1:
        if len({a["title"].casefold() for a in matches}) == 1:
            raise UserError("На приставке несколько приложений " + matches[0]["title"] +
                            ". Назовите вариант, например «Открой " + base + " вариант 1 на Apple TV».")
        raise UserError("Подходит несколько приложений. Уточните название или выберите его в карточке пульта.")
    return matches[0]


class Bridge:
    def __init__(self):
        self.devices = {}
        self.pending = self.expiry = self.player = None
        self.lock = asyncio.Lock()
        self.seen = {}
        self.enrollment = Enrollment()
        self.admin_runner = None
        self.file = STATE / "pair.json"
        self.saved = json.loads(self.file.read_text()) if self.file.exists() else {}

    async def scan(self):
        found = await pyatv.scan(asyncio.get_running_loop(), timeout=3)
        self.devices = {d.identifier: d for d in found if d.identifier
                        and d.device_info.model.name.startswith("Gen")
                        and d.get_service(Protocol.Companion)}
        return [{"id": key, "name": d.name} for key, d in self.devices.items()]

    async def cancel_pair(self):
        if self.expiry:
            self.expiry.cancel()
            self.expiry = None
        if self.pending:
            _, handler = self.pending
            self.pending = None
            await handler.close()

    async def expired(self, handler):
        async with self.lock:
            if self.pending and self.pending[1] is handler:
                await self.cancel_pair()

    def disconnect(self):
        if self.player:
            self.player.close()
            self.player = None

    async def connect(self):
        if not self.saved:
            raise UserError("Сначала нажмите «Подключить Apple TV» в карточке пульта.")
        if self.player and shield.is_blocking(self.player):
            self.disconnect()
        if self.player:
            return self.player
        self.player = await self.open_paired()
        return self.player

    async def open_paired(self):
        if not self.saved:
            raise UserError("Сначала привяжите Apple TV в карточке пульта.")
        key = self.saved["id"]
        device = self.devices.get(key)
        if not device:
            await self.scan()
            device = self.devices.get(key)
        if not device:
            raise UserError("Связанная Apple TV сейчас не обнаружена.")
        device.set_credentials(Protocol.Companion, self.saved["credentials"])
        return await pyatv.connect(device, asyncio.get_running_loop(), protocol=Protocol.Companion)

    async def dispatch(self, op, args):
        if op == "status":
            return {"paired": self.saved.get("name", ""), "pending": bool(self.pending)}
        if op == "scan":
            return {"devices": await self.scan(), "paired": self.saved.get("name", "")}
        if op == "pair":
            device = self.devices.get(args.get("id"))
            if not device:
                raise UserError("Обновите список и выберите приставку.")
            await self.cancel_pair()
            handler = await pyatv.pair(device, Protocol.Companion, asyncio.get_running_loop(), name="YaJarvis")
            try:
                await handler.begin()
            except BaseException:
                await handler.close()
                raise
            self.pending = (device, handler)
            self.expiry = asyncio.get_running_loop().call_later(
                120, lambda: asyncio.ensure_future(self.expired(handler)))
            return {"message": "Введите PIN с экрана " + device.name}
        if op == "finish":
            pin = args.get("pin", "")
            if not self.pending or not re.fullmatch(r"[0-9]{4}", pin):
                raise UserError("Запросите новый PIN на выбранной приставке и введите четыре цифры.")
            device, handler = self.pending
            try:
                handler.pin(pin)
                await handler.finish()
                if not handler.has_paired or not handler.service.credentials:
                    raise UserError("Apple TV не подтвердила сопряжение.")
                saved = dict(id=device.identifier, name=device.name, credentials=handler.service.credentials)
                tmp = self.file.with_suffix(".tmp")
                tmp.write_text(json.dumps(saved))
                tmp.replace(self.file)
                self.disconnect()
                self.saved = saved
            finally:
                await self.cancel_pair()
            return {"paired": self.saved["name"], "message": "Подключена " + self.saved["name"]}
        if op != "remote":
            raise UserError("Неизвестный запрос.")
        action = args.get("action")
        if action not in ACTIONS | {"launch", "apps", "wake", "sleep", "youtube_latest"}:
            raise UserError("Неизвестная команда пульта.")
        if action == "youtube_latest":
            return await self.launch_latest(args.get("channel", ""), args.get("youtube_confirm") is True)
        try:
            return await self.remote(action, args)
        except BlockedStateError:
            # pyatv's guard rejects a closed facade before invoking its command.
            self.disconnect()
            return await self.remote(action, args)

    async def launch_latest(self, channel, confirm=False):
        if not self.saved:
            raise UserError("Сначала привяжите Apple TV в карточке пульта.")
        video, title = await asyncio.get_running_loop().run_in_executor(None, latest_video, channel)
        # pyatv 0.10.3 may still expose a previous idle Companion session.
        # Open one transport for this launch and never resend an ambiguous request.
        try:
            dev = await self.open_paired()
        except UserError:
            raise
        except Exception as err:
            logging.warning("YouTube connect: %s", type(err).__name__)
            raise UserError("Не удалось подключиться к привязанной Apple TV.") from err
        try:
            await dev.apps.launch_app("youtube://watch/" + video)
        except UserError:
            raise
        except Exception as err:
            logging.warning("YouTube launch: %s", type(err).__name__)
            raise UserError("От Apple TV не пришло подтверждение запуска ролика.") from err
        else:
            message = "На Apple TV отправлен выпуск «" + title + "»."
            if confirm:
                # Companion sends Select to the focused control. Give tvOS time
                # to present its dialog and never retry an ambiguous key press.
                await asyncio.sleep(1)
                try:
                    await dev.remote_control.select()
                    message += " На приставку отправлено ОК."
                except Exception as err:
                    logging.warning("YouTube select: %s", type(err).__name__)
                    message += " Проверьте окно подтверждения на телевизоре."
        finally:
            try:
                dev.close()
            except Exception as err:
                logging.warning("YouTube close: %s", type(err).__name__)
        logging.getLogger("atv.youtube").info("Apple TV accepted YouTube launch")
        return {"message": message, "video_id": video}

    async def remote(self, action, args):
        dev = await self.connect()
        if action in ACTIONS:
            await getattr(dev.remote_control, action)()
        elif action in {"wake", "sleep"}:
            await (dev.power.turn_on() if action == "wake" else dev.power.turn_off())
        else:
            try:
                installed = await dev.apps.app_list()
            except Exception as err:
                if isinstance(err, asyncio.TimeoutError) or isinstance(err.__cause__, asyncio.TimeoutError):
                    self.disconnect()
                    raise UserError("Apple TV не ответила на запрос списка приложений вовремя.") from err
                raise
            apps = app_choices(installed)
            if action == "apps":
                if "page" not in args:
                    return {"message": ", ".join(a["name"] for a in apps)[:1200]
                            or "Приставка вернула пустой список приложений."}
                page = args["page"]
                if type(page) is not int or page < 0:
                    raise UserError("Обновите список приложений.")
                start = page * 40
                return {"apps": [{"id": a["id"], "name": a["name"]}
                                 for a in apps[start:start + 40]],
                        "more": start + 40 < len(apps)}
            selected = requested_app(apps, args.get("app", ""))
            try:
                await dev.apps.launch_app(selected["id"])
            except BlockedStateError:
                raise
            except Exception as err:
                if isinstance(err, (asyncio.TimeoutError, ConnectionError)) or isinstance(
                        err.__cause__, (asyncio.TimeoutError, ConnectionError)):
                    self.disconnect()
                    raise UserError("Подтверждение запуска не пришло. Проверьте экран Apple TV.") from err
                raise
            return {"message": "Команда запуска отправлена: " + selected["name"]}
        return {"message": "Готово."}

    async def enroll(self, request):
        if request.remote != REMOTE:
            raise web.HTTPForbidden()
        try:
            data = self.enrollment.redeem(await request.json(), KEY)
        except (ValueError, EnrollmentError) as err:
            message = str(err) if isinstance(err, EnrollmentError) else "Неверный запрос подключения."
            return web.json_response({"error": message}, status=403, headers={"Cache-Control": "no-store"})
        return web.json_response(data, headers={"Cache-Control": "no-store"})

    async def issue_code(self, request):
        sock = request.transport.get_extra_info("socket")
        if sock is None or not hasattr(socket, "SO_PEERCRED"):
            raise web.HTTPForbidden()
        _, uid, _ = struct.unpack("3i", sock.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, 12))
        if uid != 0:
            raise web.HTTPForbidden()
        return web.json_response({"code": self.enrollment.issue(), "station": REMOTE,
                                  "host": os.environ["ATV_BIND"]}, headers={"Cache-Control": "no-store"})

    async def start_admin(self, app):
        admin = web.Application(client_max_size=1024)
        admin.router.add_post("/code", self.issue_code)
        self.admin_runner = web.AppRunner(admin, access_log=None)
        await self.admin_runner.setup()
        path = STATE / "enrollment.sock"
        try:
            path.unlink()
        except FileNotFoundError:
            pass
        await web.UnixSite(self.admin_runner, str(path)).start()
        path.chmod(0o600)

    async def handle(self, request):
        if request.remote != REMOTE:
            raise web.HTTPForbidden()
        body = await request.read()
        nonce = request.headers.get("X-ATV-Nonce", "")
        stamp = request.headers.get("X-ATV-Time", "")
        if not re.fullmatch("[0-9a-f]{32}", nonce) or not re.fullmatch("[0-9]{10}", stamp):
            raise web.HTTPForbidden()
        now = time.time()
        signed = (nonce + "." + stamp + ".").encode() + body
        expected = hmac.new(KEY, signed, hashlib.sha256).hexdigest()
        if abs(now - int(stamp)) > 90 or not hmac.compare_digest(expected, request.headers.get("X-ATV-Sign", "")):
            raise web.HTTPForbidden()
        self.seen = {k: t for k, t in self.seen.items() if t >= now - 181}
        if nonce in self.seen:
            raise web.HTTPForbidden()
        self.seen[nonce] = now
        try:
            args = json.loads(body)
            async with self.lock:
                try:
                    data = await asyncio.wait_for(self.dispatch(args["op"], args), 12)
                except UserError:
                    raise
                except Exception:
                    self.disconnect()
                    raise
        except UserError as err:
            data = {"error": str(err)}
        except Exception as err:
            frames = traceback.extract_tb(err.__traceback__)[-5:]
            logging.warning("Apple TV operation: %s at %s", type(err).__name__,
                            " > ".join(f"{Path(f.filename).name}:{f.name}:{f.lineno}" for f in frames))
            data = {"error": "Apple TV не подтвердила запрос. Проверьте приставку и повторите."}
        raw = json.dumps(data, ensure_ascii=False).encode()
        sig = hmac.new(KEY, (nonce + ".reply.").encode() + raw, hashlib.sha256).hexdigest()
        return web.Response(body=raw, content_type="application/json", headers={"X-ATV-Reply": sig})

    async def cleanup(self, app):
        await self.cancel_pair()
        self.disconnect()
        if self.admin_runner:
            await self.admin_runner.cleanup()


if __name__ == "__main__":
    logging.basicConfig(level=logging.WARNING)
    logging.getLogger("atv.youtube").setLevel(logging.INFO)
    os.umask(0o077)
    enable_tv_remote_session()
    bridge = Bridge()
    app = web.Application(client_max_size=4096)
    app.router.add_post("/v1/apple-tv", bridge.handle)
    app.router.add_post("/v1/enroll", bridge.enroll)
    app.on_startup.append(bridge.start_admin)
    app.on_cleanup.append(bridge.cleanup)
    web.run_app(app, host=str(ipaddress.IPv4Address(os.environ["ATV_BIND"])), port=19844, access_log=None)
