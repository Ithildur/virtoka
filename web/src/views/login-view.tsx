import { Alert } from "@heroui/react/alert";
import { Button } from "@heroui/react/button";
import { Checkbox } from "@heroui/react/checkbox";
import { FieldError } from "@heroui/react/field-error";
import { Form } from "@heroui/react/form";
import { Input } from "@heroui/react/input";
import { InputGroup } from "@heroui/react/input-group";
import { Surface } from "@heroui/react/surface";
import { Label } from "@heroui/react/label";
import { TextField } from "@heroui/react/textfield";
import { AlertTriangle, Copy, Eye, EyeOff, KeyRound, Languages, LockKeyhole, Mail } from "lucide-react";
import { useState, type FormEvent } from "react";

import { accountAPI, ApiError, apiMessage } from "../api/client";
import type { Principal } from "../api/types";
import { useI18n } from "../i18n";
import { readStored, removeStored, writeStored } from "../lib/browser-storage";
import { useBranding, usePageTitle } from "../components/appearance-provider";
import { SiteLogo } from "../components/site-logo";
import { IconButton } from "../components/ui";

type Enrollment = { challenge_token: string; secret: string; uri: string; qr_code: string; expires_at: string };
type Stage = "login" | "mfa-choice" | "mfa-skip-confirm";
type EnrollmentCompletion = { recoveryCodes: string[] };

export function LoginView({ onLogin }: { onLogin: (principal: Principal) => void }) {
  const { locale, setLocale, t } = useI18n();
  const { site_name, logo_url, favicon_url } = useBranding();
  const [account, setAccount] = useState(() => readStored("virtoka.login.account") ?? "");
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [secondFactor, setSecondFactor] = useState("");
  const [remember, setRemember] = useState(account !== "");
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [stage, setStage] = useState<Stage>("login");
  const [enrollment, setEnrollment] = useState<Enrollment | null>(null);
  const [showManualSecret, setShowManualSecret] = useState(false);
  const [copyStatus, setCopyStatus] = useState<"idle" | "success" | "error">("idle");
  const [completion, setCompletion] = useState<EnrollmentCompletion | null>(null);
  const [generateRecoveryCodes, setGenerateRecoveryCodes] = useState(true);
  const [recoverySkipConfirm, setRecoverySkipConfirm] = useState(false);
  const authenticationMessage = (cause: unknown, unauthorized: string) =>
    cause instanceof ApiError && cause.code === "unauthorized" ? t(unauthorized) : apiMessage(cause);
  const title = completion
    ? t(completion.recoveryCodes.length ? "保存恢复代码" : "MFA 已启用")
    : enrollment
      ? t("启用双因素认证")
      : stage === "mfa-choice"
        ? t("登录保护")
        : stage === "mfa-skip-confirm"
          ? t("确认不配置 MFA")
          : t("登录");
  usePageTitle(title);

  const copy = async (value: string) => {
    try {
      await navigator.clipboard.writeText(value);
      setCopyStatus("success");
    } catch {
      setCopyStatus("error");
    }
  };

  const finishLogin = (response: { principal: Principal }) => {
    if (remember) writeStored("virtoka.login.account", account);
    else removeStored("virtoka.login.account");
    setPassword("");
    setSecondFactor("");
    onLogin(response.principal);
  };

  const authenticate = async (withoutMFAConfirmed = false) => {
    setPending(true);
    setError(null);
    try {
      const response = await accountAPI<{ principal: Principal }>("/api/v1/auth/login", {
        method: "POST",
        body: { account, password, second_factor: secondFactor, without_mfa_confirmed: withoutMFAConfirmed },
      });
      finishLogin(response);
    } catch (cause) {
      if (cause instanceof ApiError && cause.code === "mfa_choice_required") {
        setStage("mfa-choice");
        setShowPassword(false);
        setSecondFactor("");
      } else {
        setError(authenticationMessage(cause, "登录信息不正确，请检查邮箱、密码和验证码"));
      }
    } finally {
      setPending(false);
    }
  };

  const login = (event: FormEvent) => {
    event.preventDefault();
    void authenticate();
  };

  const startEnrollment = async () => {
    setPending(true);
    setError(null);
    try {
      const value = await accountAPI<Enrollment>("/api/v1/auth/mfa/enrollment", { method: "POST", body: { account, password } });
      setEnrollment(value);
      setShowManualSecret(false);
      setCopyStatus("idle");
      setSecondFactor("");
      setGenerateRecoveryCodes(true);
      setRecoverySkipConfirm(false);
    } catch (cause) {
      setError(authenticationMessage(cause, "邮箱或密码不正确"));
    } finally {
      setPending(false);
    }
  };

  const confirmEnrollment = async (event: FormEvent) => {
    event.preventDefault();
    if (!enrollment) return;
    if (!generateRecoveryCodes && !recoverySkipConfirm) {
      setRecoverySkipConfirm(true);
      return;
    }
    setPending(true);
    setError(null);
    try {
      const result = await accountAPI<{ recovery_codes: string[] }>("/api/v1/auth/mfa/enrollment/confirm", {
        method: "POST",
        body: {
          challenge_token: enrollment.challenge_token,
          code: secondFactor,
          generate_recovery_codes: generateRecoveryCodes,
        },
      });
      setCompletion({ recoveryCodes: result.recovery_codes });
      setCopyStatus("idle");
      setEnrollment(null);
      setStage("login");
      setSecondFactor("");
      setRecoverySkipConfirm(false);
    } catch (cause) {
      setError(authenticationMessage(cause, "动态代码不正确或已过期"));
    } finally {
      setPending(false);
    }
  };

  return (
    <main className="auth-page grid min-h-dvh place-items-center bg-background text-foreground">
      <Surface className="auth-form w-full min-w-0 max-w-[440px]">
        <div className="mb-7 flex items-center gap-2.5">
          <SiteLogo />
          <div className="min-w-0 flex-1 wrap-anywhere">
            <p className="text-base font-semibold tracking-tight">{site_name}</p>
            {site_name === t("app.name") && !logo_url && !favicon_url ? (
              <p className="text-xs text-muted">{t("app.subtitle")}</p>
            ) : null}
          </div>
          <Button className="-mr-2 gap-1.5 px-2 text-muted" size="sm" variant="ghost" onPress={() => setLocale(locale === "zh" ? "en" : "zh")}>
            <Languages aria-hidden="true" className="size-4" />
            {t(locale === "zh" ? "language.en" : "language.zh")}
          </Button>
        </div>
        <h1 className="mb-6 text-2xl font-semibold tracking-tight">{title}</h1>
        {error ? <Alert className="mb-5" role="alert" status="danger"><Alert.Indicator><AlertTriangle className="size-4" /></Alert.Indicator><Alert.Content><Alert.Description>{error}</Alert.Description></Alert.Content></Alert> : null}
        {completion ? (
          <div className="grid gap-4">
            {completion.recoveryCodes.length ? <>
              <p className="text-sm leading-6 text-muted">{t("恢复代码仅显示一次，请妥善保存。")}</p>
              <pre className="select-all rounded-lg border border-separator bg-surface-secondary p-3 text-xs leading-6">{completion.recoveryCodes.join("\n")}</pre>
              <Button onPress={() => { void copy(completion.recoveryCodes.join("\n")); }}><Copy className="size-4" />{t("复制恢复代码")}</Button>
              {copyStatus !== "idle" ? <p role="status" className={copyStatus === "error" ? "text-sm text-danger" : "text-sm text-muted"}>{t(copyStatus === "success" ? "已复制" : "复制失败，请手动复制")}</p> : null}
            </> : <p className="text-sm leading-6 text-muted">{t("未生成恢复代码。")}</p>}
            <Button variant="secondary" onPress={() => setCompletion(null)}>{t("返回登录")}</Button>
          </div>
        ) : enrollment ? (
          <Form className="grid gap-4" onSubmit={confirmEnrollment}>
            {showManualSecret ? <div className="grid gap-2"><div className="flex items-center gap-2 rounded-lg border border-separator bg-surface-secondary p-3"><code className="min-w-0 flex-1 break-all text-xs">{enrollment.secret}</code><Button size="sm" variant="ghost" onPress={() => { void copy(enrollment.secret); }}><Copy className="size-4" />{t("复制密钥")}</Button></div>{copyStatus !== "idle" ? <p role="status" className={copyStatus === "error" ? "text-sm text-danger" : "text-sm text-muted"}>{t(copyStatus === "success" ? "已复制" : "复制失败，请手动复制")}</p> : null}</div> : <img src={enrollment.qr_code} alt={t("认证器二维码")} className="size-48 rounded-lg bg-white p-3" />}
            <Button className="w-fit" size="sm" type="button" variant="ghost" onPress={() => { setShowManualSecret(!showManualSecret); setCopyStatus("idle"); }}>{t(showManualSecret ? "显示二维码" : "手动输入密钥")}</Button>
            <TextField fullWidth isRequired name="code" value={secondFactor} onChange={setSecondFactor}>
              <Label>{t("6 位动态代码")}</Label><Input autoComplete="one-time-code" inputMode="numeric" /><FieldError />
            </TextField>
            <Checkbox isSelected={generateRecoveryCodes} onChange={(selected) => { setGenerateRecoveryCodes(selected); setRecoverySkipConfirm(false); }}>
              <Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control><span>{t("生成恢复代码")}</span></Checkbox.Content>
            </Checkbox>
            {recoverySkipConfirm ? <Alert status="warning"><Alert.Indicator><AlertTriangle className="size-4" /></Alert.Indicator><Alert.Content><Alert.Title>{t("确认不生成恢复代码")}</Alert.Title><Alert.Description>{t("认证器不可用时，无法使用恢复代码登录。")}</Alert.Description></Alert.Content></Alert> : null}
            <Button fullWidth isPending={pending} type="submit">{t(generateRecoveryCodes ? "启用 MFA 并生成恢复代码" : recoverySkipConfirm ? "再次确认并启用 MFA" : "启用 MFA")}</Button>
            <Button fullWidth type="button" variant="secondary" onPress={() => { setEnrollment(null); setStage("mfa-choice"); setSecondFactor(""); setRecoverySkipConfirm(false); setError(null); }}>{t("返回")}</Button>
          </Form>
        ) : stage === "mfa-choice" ? (
          <div className="grid gap-3">
            <p className="mb-1 text-sm leading-6 text-muted">{t("此管理账号尚未配置 MFA。")}</p>
            <Button fullWidth isPending={pending} onPress={() => { void startEnrollment(); }}>{t("配置 MFA")}</Button>
            <Button fullWidth variant="secondary" onPress={() => setStage("mfa-skip-confirm")}>{t("不配置 MFA")}</Button>
          </div>
        ) : stage === "mfa-skip-confirm" ? (
          <div className="grid gap-3">
            <Alert status="warning"><Alert.Indicator><AlertTriangle className="size-4" /></Alert.Indicator><Alert.Content><Alert.Title>{t("仅使用密码登录")}</Alert.Title><Alert.Description>{t("本次会话不受第二因素保护。")}</Alert.Description></Alert.Content></Alert>
            <Button fullWidth isPending={pending} variant="danger-soft" onPress={() => { void authenticate(true); }}>{t("再次确认并登录")}</Button>
            <Button fullWidth variant="secondary" onPress={() => { setStage("mfa-choice"); setError(null); }}>{t("返回")}</Button>
          </div>
        ) : (
          <Form className="grid gap-4" onSubmit={login}>
            <TextField fullWidth isRequired name="email" value={account} onChange={setAccount}>
              <Label>{t("邮箱")}</Label>
              <InputGroup>
                <InputGroup.Prefix><Mail aria-hidden="true" className="size-4" /></InputGroup.Prefix>
                <InputGroup.Input autoCapitalize="none" autoComplete="username" inputMode="email" spellCheck={false} />
              </InputGroup>
              <FieldError />
            </TextField>
            <TextField fullWidth isRequired name="password" type={showPassword ? "text" : "password"} value={password} onChange={setPassword}>
              <Label>{t("密码")}</Label>
              <InputGroup>
                <InputGroup.Prefix><LockKeyhole aria-hidden="true" className="size-4" /></InputGroup.Prefix>
                <InputGroup.Input autoComplete="current-password" />
                <InputGroup.Suffix>
                  <IconButton label={t(showPassword ? "隐藏密码" : "显示密码")} size="sm" type="button" variant="ghost" onPress={() => setShowPassword(!showPassword)}>
                    {showPassword ? <EyeOff aria-hidden="true" className="size-4" /> : <Eye aria-hidden="true" className="size-4" />}
                  </IconButton>
                </InputGroup.Suffix>
              </InputGroup>
              <FieldError />
            </TextField>
            <TextField fullWidth name="second_factor" value={secondFactor} onChange={setSecondFactor}>
              <Label>{t("动态代码或恢复代码")}</Label>
              <InputGroup>
                <InputGroup.Prefix><KeyRound aria-hidden="true" className="size-4" /></InputGroup.Prefix>
                <InputGroup.Input autoComplete="one-time-code" spellCheck={false} />
              </InputGroup>
              <FieldError />
            </TextField>
            <Checkbox isSelected={remember} onChange={setRemember}>
              <Checkbox.Content className="flex items-center gap-2 text-sm"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control><span>{t("记住账号")}</span></Checkbox.Content>
            </Checkbox>
            <Button className="mt-1 h-11" fullWidth isPending={pending} type="submit">{t("登录")}</Button>
          </Form>
        )}
      </Surface>
    </main>
  );
}
