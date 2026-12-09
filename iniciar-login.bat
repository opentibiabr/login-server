@echo off
rem Liga o login-server do TibiaServidor (HTTP em 127.0.0.1:8090, gRPC em 127.0.0.1:9090).
rem As configuracoes e senhas ficam no arquivo .env desta pasta (o login-server le o .env da pasta atual).
rem A porta 8090 foi escolhida porque a 8088 ja e usada pelo Docker Desktop neste PC.
cd /d "%~dp0"
if not exist ".env" (
    echo Falta o arquivo .env em %~dp0. Copie o .env.example e preencha.
    pause
    exit /b 1
)
title Login-server TibiaServidor
login-server.exe
