import type {ComponentPropsWithoutRef} from 'react';

type Props = Omit<ComponentPropsWithoutRef<'input'>, 'type' | 'value' | 'onChange' | 'onBlur'> & {
  value?: number | null;
  onChange: (value: number) => void;
};

export default function CountInput({value, onChange, ...props}: Props) {
  return <input {...props} type="number" inputMode="numeric" step={1}
    value={typeof value === 'number' && Number.isFinite(value) ? value : ''}
    onChange={event => onChange(event.currentTarget.valueAsNumber)}
    onBlur={event => {
      const input = event.currentTarget;
      if (Number.isFinite(input.valueAsNumber)) input.value = String(input.valueAsNumber);
    }}/>;
}
