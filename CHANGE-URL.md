# 更换大屏网址

在维护终端中执行：

```sh
sudoedit /etc/screen-kiosk.conf
sudo systemctl restart screen-kiosk
```

保持格式为：

```sh
SCREEN_URL='https://实际网址'
```

网址中若含单引号，请改用百分号编码后再填写。
