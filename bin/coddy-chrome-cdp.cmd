@echo off
rem Browser launcher for: coddy desktop --browser <this file>
rem Adds the DevTools port and keeps Coddy's own Chrome profile, so gooddy-acp
rem can share the Google session without closing or backgrounding the window.
node "%~dp0coddy-chrome-cdp.js" %*
