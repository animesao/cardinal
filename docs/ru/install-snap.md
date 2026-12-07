<!-- cardinal-version:start -->
**Documentation version:** `2.5.0`
**Project release:** `v2.5.0`
<!-- cardinal-version:end -->

# Установка cardinal через Snap

## Статус

Snap-пакеты **пока не публикуются** ни в GitHub Releases, ни в Snap Store, поэтому прежние команды загрузки не работали. Соберите snap из этого репозитория, пока не появится релиз в store.

## Сборка из исходников

```bash
git clone https://github.com/animesao/cardinal.git
cd cardinal
snapcraft
sudo snap install --dangerous --classic ./cardinal_*.snap
```

## Что вы получаете

- Бинарник в `/snap/bin/cardinal`
- Classic confinement (полный доступ к системе)
- Автоматический алиас: команда `cardinal` доступна глобально

## Проверка

```bash
cardinal version
cardinal doctor
```

## Удаление

```bash
sudo snap remove cardinal
cardinal bootstrap --remove
sudo rm -rf ~/.cardinal
```
