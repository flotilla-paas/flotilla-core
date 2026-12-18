package api

const loginPageHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Flotilla Login</title>
<style>
body{margin:0;min-height:100vh;display:grid;place-items:center;background:#0f172a;color:#e2e8f0;font-family:system-ui,sans-serif}
main{width:min(22rem,90vw);padding:2rem;border:1px solid #334155;border-radius:1rem;background:#111827}
h1{margin:0 0 1.5rem;font-size:1.5rem}
label{display:block;margin-bottom:1rem;font-size:.875rem}
input{box-sizing:border-box;width:100%;margin-top:.35rem;padding:.65rem;border:1px solid #475569;border-radius:.5rem;background:#0f172a;color:#e2e8f0}
button{width:100%;padding:.7rem;border:0;border-radius:.5rem;background:#38bdf8;color:#082f49;font-weight:700;cursor:pointer}
</style>
</head>
<body>
<main>
<h1>Flotilla</h1>
<form method="post" action="/login">
<label>Username<input name="username" autocomplete="username" value="{{username}}" required></label>
<label>Password<input name="password" type="password" autocomplete="current-password" required></label>
<button type="submit">Sign in</button>
</form>
</main>
</body>
</html>
`
