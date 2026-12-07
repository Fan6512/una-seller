import { useId, useLayoutEffect, useRef, type ComponentPropsWithRef, type ComponentPropsWithoutRef, type ReactNode } from "react";
import "./ui.css";

export type ControlSize = "compact" | "standard" | "important";
export type ButtonVariant = "primary" | "secondary" | "outline" | "ghost" | "destructive";
export type StatusTone = "neutral" | "success" | "progress" | "warning" | "danger" | "ai";

function classes(...names: (string | undefined)[]) {
  return names.filter(Boolean).join(" ");
}

type ButtonProps = ComponentPropsWithRef<"button"> & {
  variant?: ButtonVariant;
  size?: ControlSize;
  loading?: boolean;
};

export function Button({ variant = "primary", size = "standard", loading = false, disabled, type = "button",
  className, children, ...props }: ButtonProps) {
  return <button {...props} type={type} disabled={disabled || loading} aria-busy={loading || undefined}
    className={classes("una-button", "una-button-" + variant, "una-size-" + size, className)}>
    <span className="una-button-label">{children}</span>
    {loading && <span className="una-button-spinner" aria-hidden="true" />}
  </button>;
}

type FieldBinding = {
  id: string;
  required?: boolean;
  "aria-describedby"?: string;
  "aria-invalid"?: true;
};

// Explicit render binding supports native controls without cloning or inventing values.
// The label and field messages use stable IDs, including multiple fields per form.
export function Field({ id, label, unit, hint, error, required, children }: {
  id?: string;
  label: ReactNode;
  unit?: string;
  hint?: string;
  error?: string;
  required?: boolean;
  children: (binding: FieldBinding) => ReactNode;
}) {
  const generated = useId();
  const controlId = id ?? generated;
  const describedBy = [hint ? controlId + "-hint" : "", error ? controlId + "-error" : ""].filter(Boolean).join(" ");
  return <div className="una-field">
    <label htmlFor={controlId} className="una-field-label">{label}{unit && <span className="una-field-unit">（{unit}）</span>}
      {required && <span aria-hidden="true" className="una-field-required"> *</span>}</label>
    {children({ id: controlId, required, "aria-describedby": describedBy || undefined, "aria-invalid": error ? true : undefined })}
    {hint && <small id={controlId + "-hint"} className="una-field-hint">{hint}</small>}
    {/* Keep the live region mounted before an error arrives; do not move focus. */}
    <small id={controlId + "-error"} className="una-field-error" aria-live="polite" aria-atomic="true">{error || ""}</small>
  </div>;
}

type InputProps = Omit<ComponentPropsWithRef<"input">, "size"> & { size?: ControlSize };
export function Input({ size = "standard", className, ...props }: InputProps) {
  return <input {...props} className={classes("una-input", "una-size-" + size, className)} />;
}

// Forward the string supplied by the native number input unchanged, including
// empty values. Browser sanitization/validation still applies: intermediate
// lexical input is not guaranteed to survive. Do not parse, round or clamp.
export function NumberInput({ step = "any", ...props }: Omit<InputProps, "type">) {
  return <Input {...props} type="number" step={step} inputMode={props.inputMode ?? "decimal"} />;
}

type SelectProps = Omit<ComponentPropsWithRef<"select">, "size" | "multiple"> & { size?: ControlSize };
export function Select({ size = "standard", className, ...props }: SelectProps) {
  return <select {...props} className={classes("una-input", "una-size-" + size, className)} />;
}

type CheckProps = Omit<ComponentPropsWithoutRef<"input">, "type" | "children" | "className" | "role" | "aria-checked"> & {
  label: ReactNode;
  className?: string;
};
export function Checkbox({ label, indeterminate = false, className, onChange, ...props }: CheckProps & { indeterminate?: boolean }) {
  const ref = useRef<HTMLInputElement>(null);
  const committedMixed = useRef(indeterminate);
  // Native activation clears indeterminate independently of React props.
  // Synchronize on every commit, even when the controlled prop is unchanged.
  useLayoutEffect(() => {
    committedMixed.current = indeterminate;
    if (ref.current) ref.current.indeterminate = indeterminate;
  });
  return <label className={classes("una-check", className)}>
    <input {...props} ref={ref} type="checkbox" onChange={event => {
      const node = event.currentTarget;
      try {
        onChange?.(event);
      } finally {
        // Preserve the last committed prop while an asynchronous selection is
        // pending; a synchronous commit or unmount must not restore stale state.
        if (ref.current === node) node.indeterminate = committedMixed.current;
      }
    }} />
    <span>{label}</span>
  </label>;
}

export function Switch({ label, className, ...props }: CheckProps) {
  return <label className={classes("una-switch", className)}>
    <input {...props} type="checkbox" role="switch" />
    <span className="una-switch-track" aria-hidden="true" />
    <span>{label}</span>
  </label>;
}

export function Badge({ tone = "neutral", children }: { tone?: StatusTone; children: ReactNode }) {
  return <span className={"una-badge una-badge-" + tone}>{children}</span>;
}
