import { useMutation, useQueryClient } from "@tanstack/react-query";
import { type FormEvent, useState } from "react";
import { useLocation, useNavigate } from "react-router";
import { api, call } from "../api/client";
import { Button } from "../components/Button";
import { TextField } from "../components/TextField";

export function Login() {
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const from = (useLocation().state as { from?: string } | null)?.from ?? "/";

  const login = useMutation({
    mutationFn: () => call(api.login({ username, password })),
    onSuccess: (me) => {
      queryClient.setQueryData(["me"], me);
      navigate(from, { replace: true });
    },
  });

  const submit = (e: FormEvent) => {
    e.preventDefault();
    login.mutate();
  };

  return (
    <form className="login" onSubmit={submit}>
      <h1>modularnost</h1>
      <TextField label="Username" value={username} onChange={setUsername} autoFocus autoComplete="username" />
      <TextField label="Password" type="password" value={password} onChange={setPassword} autoComplete="current-password" />
      {login.isError && <p className="error">{login.error.message}</p>}
      <Button disabled={login.isPending}>Sign in</Button>
    </form>
  );
}
