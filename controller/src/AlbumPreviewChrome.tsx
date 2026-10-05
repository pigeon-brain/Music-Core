import {ExternalLink, X} from 'lucide-react';
import type {Album} from './AlbumBrowser';
import Artwork from './Artwork';
import './albumPreviewChrome.css';

type OpenAlbum = (album:Album)=>void;

export function AlbumPreviewHeading({album, coverId, close, open, closeLabel = '앨범 미리보기 닫기', id}: {
  album:Album; coverId?:string; close:()=>void; open?:OpenAlbum; closeLabel?:string; id?:string;
}) {
  const artists = album.artists.join(' · ');
  const cover = <Artwork assetId={coverId || album.cover_id} label=""/>;
  return <header className="album-preview-heading">
    {open ? <button type="button" className="album-preview-cover" title="앨범 열기" aria-label={`${album.title} 앨범 열기`}
      onClick={()=>open(album)}>{cover}</button> : <span className="album-preview-cover">{cover}</span>}
    <div className="album-preview-heading-text">
      <h2 id={id} title={album.title}>{album.title}</h2>
      <p title={artists}>{artists && <span className="album-preview-artists">{artists}</span>}<span className="album-preview-count">{album.count}곡</span></p>
    </div>
    <button type="button" className="album-preview-close" aria-label={closeLabel} title="닫기" onClick={close}><X size={18} aria-hidden="true"/></button>
  </header>;
}

export function AlbumPreviewOpen({album, open}: {album:Album; open:OpenAlbum}) {
  return <button type="button" className="album-preview-open" onClick={()=>open(album)}>
    <ExternalLink size={16} aria-hidden="true"/>앨범 열기
  </button>;
}
