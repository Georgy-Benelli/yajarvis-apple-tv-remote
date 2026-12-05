# Как подключить Raspberry Pi к пульту Apple TV

Понадобятся Raspberry Pi OS с systemd, Python 3, ZIP плагина и SSH-доступ к Pi и колонке. Pi, колонка и Apple TV должны видеть друг друга в домашней сети. Поиск Apple TV использует Bonjour (mDNS). Закрепите адреса Pi и колонки в DHCP. Для текущей версии службы проверена pyatv 0.10.3.

При обновлении с 0.3.0 до 0.3.1 на уже настроенной Raspberry Pi скопируйте новый bridge/server.py из ZIP (шаг 1), замените /opt/jarvis-apple-tv/server.py командой install из шага 2 и выполните sudo systemctl restart jarvis-apple-tv.service. Служба использует сохранённое сопряжение и прежний ключ.

## 1. Скопируйте службу из ZIP на Pi

На компьютере откройте терминал в папке с jarvis-plugin-arm64.zip. Подставьте имя пользователя и адрес Pi. Этот же ZIP установите через «Подключения → Плагины» на колонке.

    PI=pi@192.168.1.50
    unzip -o jarvis-plugin-arm64.zip 'bridge/*' -d apple-tv-package
    ssh "$PI" 'mkdir -p ~/jarvis-atv-bridge'
    scp apple-tv-package/bridge/* "$PI:jarvis-atv-bridge/"
    ssh "$PI"

## 2. Установите службу и зависимости на Pi

    sudo install -d /opt/jarvis-apple-tv
    sudo install -m 0644 ~/jarvis-atv-bridge/server.py /opt/jarvis-apple-tv/server.py
    sudo install -m 0644 ~/jarvis-atv-bridge/jarvis-apple-tv.service /etc/systemd/system/
    /usr/bin/python3 -s -c 'from pyatv import connect; from aiohttp import web'

Если проверка импорта прошла и уже установлена pyatv 0.10.3, переходите к шагу 3. Для новой установки создайте отдельное окружение службы. Это позволит сохранить системные пакеты других приложений на Pi.

    sudo apt-get update
    sudo apt-get install -y python3-venv
    sudo python3 -m venv /opt/jarvis-apple-tv/venv
    sudo /opt/jarvis-apple-tv/venv/bin/pip install 'pyatv==0.10.3' aiohttp
    sudo /opt/jarvis-apple-tv/venv/bin/python -c 'from pyatv import connect; from aiohttp import web'
    sudo install -d /etc/systemd/system/jarvis-apple-tv.service.d
    printf '%s\n' '[Service]' 'ExecStart=' 'ExecStart=/opt/jarvis-apple-tv/venv/bin/python -s /opt/jarvis-apple-tv/server.py' | sudo tee /etc/systemd/system/jarvis-apple-tv.service.d/python.conf >/dev/null

## 3. Укажите адреса и создайте ключ

На Pi замените оба примера своими IPv4-адресами. При обновлении готовой установки сохраните существующий файл env и ключ.

    PI_IP=192.168.1.50
    STATION_IP=192.168.1.60
    sudo install -d -m 0700 /etc/jarvis-apple-tv
    sudo sh -ec 'umask 077; set -C; key=$(python3 -c "import secrets; print(secrets.token_hex(32))"); printf "ATV_BIND=%s\nATV_STATION_IP=%s\nATV_KEY_HEX=%s\n" "$1" "$2" "$key" > /etc/jarvis-apple-tv/env' sh "$PI_IP" "$STATION_IP"
    sudo systemctl daemon-reload
    sudo systemctl enable --now jarvis-apple-tv.service
    sudo systemctl restart jarvis-apple-tv.service
    systemctl is-active jarvis-apple-tv.service

Ожидаемый результат — active. При ошибке посмотрите последние строки через sudo journalctl -u jarvis-apple-tv -n 25. Служба принимает подписанные запросы с IP колонки на TCP 19844.

## 4. Передайте общий ключ колонке

После установки плагина вернитесь на компьютер (exit). Подставьте адреса, путь к SSH-ключу колонки и её SSH-порт. Пример рассчитан на пользователя Pi с доступом sudo без пароля для чтения файла env. При другой настройке sudo передайте ключ через свой защищённый SSH-канал. На колонке нужен файл data/bridge.key плагина с 64 шестнадцатеричными символами и правами 0600.

    PI=pi@192.168.1.50
    STATION=root@192.168.1.60
    STATION_KEY="$HOME/.ssh/id_ed25519"
    ssh "$PI" "sudo -n sed -n 's/^ATV_KEY_HEX=//p' /etc/jarvis-apple-tv/env" | ssh -i "$STATION_KEY" -p 2222 "$STATION" 'set -e; umask 077; dir=/data/opt/jarvisd/plugins/apple-tv-remote/data; cd "$dir"; IFS= read -r key; case "$key" in *[!0-9a-fA-F]*) exit 1;; esac; test "${#key}" = 64; tmp=$(mktemp ./bridge.key.XXXXXX); printf "%s\n" "$key" > "$tmp"; mv "$tmp" bridge.key'

## 5. Выберите свою Apple TV

В карточке «Пульт Apple TV» сохраните адрес Pi, нажмите «Проверить связь», затем «Подключить Apple TV». Выберите комнату и введите в карточке четырёхзначный PIN с экрана телевизора в течение двух минут.

Нажмите «Приложения», выберите установленное приложение и нажмите «Продолжить». Голосовой пример — «Джарвис, открой Plex на Apple TV». Стрелки передвигают фокус, «Выбрать» нажимает центральную кнопку, «Назад» возвращает на предыдущий экран. Реакция на «Пуск / пауза» зависит от открытого приложения и текущего экрана.

Выбранная приставка сохраняется на Raspberry Pi в `/var/lib/jarvis-apple-tv/pair.json`. После перезапуска колонки или службы Pi пульт использует прежнее сопряжение. При первой команде служба при необходимости находит ту же приставку по идентификатору. При открытии карточки над адресом Raspberry Pi появится имя сохранённой приставки.

Скажите «Джарвис, открой в ютуб последнее видео Вилсаком». Raspberry Pi читает вкладку «Видео» канала и отправляет ссылку на свежий выпуск в приложение YouTube на привязанной Apple TV. Можно назвать автора, канал или его @ник. Например, «Включи последнее видео на ютубе Александра Шумского». Если название неоднозначно, пульт попросит уточнить канал. На приставке должно быть установлено приложение YouTube. Для обновления этой команды на ранее настроенной Pi замените файл службы `server.py` из нового ZIP и перезапустите `jarvis-apple-tv.service`.

В разделе «Открывать на Apple TV по умолчанию» нажмите «+ Добавить приложение» и выберите приложение с приставки. По желанию укажите, как называть его голосом. Например, для Eliza Hub укажите «Элизу», затем нажмите «Добавить». Команда «Джарвис, открой Элизу» откроет выбранное приложение. В списке можно изменить или удалить каждую команду.
