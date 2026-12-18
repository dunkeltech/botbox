// SPDX-License-Identifier: AGPL-3.0-only

'use client';

/** An on/off setting of the build line wizard with a 44 px touch target. */
export function Switch({
  label,
  checked,
  onChange,
}: {
  label: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      onClick={() => onChange(!checked)}
      className="grid h-11 w-[52px] shrink-0 place-items-center focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
    >
      <span
        className={`block h-[30px] w-[52px] rounded-pill p-[3px] ${checked ? 'bg-green' : 'bg-on-dark-muted'}`}
      >
        <span
          className={`block h-6 w-6 rounded-full bg-paper transition-transform duration-150 ${checked ? 'translate-x-[22px]' : ''}`}
        />
      </span>
    </button>
  );
}
