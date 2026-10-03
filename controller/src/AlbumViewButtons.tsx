import type {AlbumView} from './displayPreferences';
import {Grid2X2, List, Layers} from 'lucide-react';
import './albumViewButtons.css';

const choices = [
  {value: 'grid', label: '커버 그리드', Icon: Grid2X2},
  {value: 'list', label: '목록', Icon: List},
  {value: 'stack', label: '디스크 스택', Icon: Layers},
] as const;

export default function AlbumViewButtons({value, onChange, label = '앨범 보기 방식', includeStack = true}: {
  value: AlbumView;
  onChange: (value: AlbumView) => void;
  label?: string;
  includeStack?: boolean;
}) {
  return <div className="album-view-buttons" role="group" aria-label={label}>
    {choices.filter(choice => includeStack || choice.value !== 'stack').map(({value: next, label: title, Icon}) => <button key={next} type="button" title={title} aria-label={title} aria-pressed={value === next}
      onClick={() => onChange(next)}><Icon size={18} aria-hidden="true"/></button>)}
  </div>;
}
