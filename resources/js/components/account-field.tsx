import { useId, useState, type InputHTMLAttributes } from 'react';

interface AccountFieldProps extends InputHTMLAttributes<HTMLInputElement> {
    label: string;
    error?: string;
    hint?: string;
}

export function focusFirstInvalid(errors: Record<string, string>) {
    const firstKey = Object.keys(errors)[0];
    if (!firstKey) return;
    window.requestAnimationFrame(() => {
        const field = document.querySelector<HTMLElement>(`[name="${CSS.escape(firstKey)}"], [aria-invalid="true"]`);
        field?.focus();
    });
}

export function AccountField({
    label,
    error,
    hint,
    id: providedId,
    className,
    onBlur,
    onInput,
    onInvalid,
    ...input
}: AccountFieldProps) {
    const generatedId = useId();
    const id = providedId ?? generatedId;
    const hintId = `${id}-hint`;
    const errorId = `${id}-error`;
    const [userInvalid, setUserInvalid] = useState(false);

    const invalid = Boolean(error) || userInvalid;
    const describedBy = [hint ? hintId : null, error ? errorId : null].filter(Boolean).join(' ') || undefined;

    function syncValidity(element: HTMLInputElement) {
        try {
            setUserInvalid(element.matches(':user-invalid'));
        } catch {
            setUserInvalid(!element.validity.valid);
        }
    }

    return (
        <div className="form-field">
            <label htmlFor={id}>{label}</label>
            {hint && (
                <p className="form-hint" id={hintId}>
                    {hint}
                </p>
            )}
            <input
                {...input}
                id={id}
                className={className ? `field ${className}` : 'field'}
                aria-invalid={invalid ? 'true' : 'false'}
                aria-describedby={describedBy}
                onBlur={(event) => {
                    syncValidity(event.currentTarget);
                    onBlur?.(event);
                }}
                onInput={(event) => {
                    if (userInvalid) syncValidity(event.currentTarget);
                    onInput?.(event);
                }}
                onInvalid={(event) => {
                    setUserInvalid(true);
                    onInvalid?.(event);
                }}
            />
            {error && (
                <p className="form-error" id={errorId}>
                    {error}
                </p>
            )}
        </div>
    );
}
