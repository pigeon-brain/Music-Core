const crypto=require('node:crypto');
const hash=value=>crypto.createHash('sha256').update(value).digest('hex');
const mbid=/^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$/i;
const opening=new Map([['(',')'],['（','）'],['[',']'],['［','］'],['{','}'],['｛','｝'],['「','」'],['『','』'],['【','】'],['〈','〉'],['《','》']]);
const closing=new Set(opening.values());
const clean=value=>String(value||'').trim().normalize('NFC');
/** Split clear credit joiners only outside matched/nested parentheses. Ordinary
 * commas, ampersands and slashes remain part of names, including AC/DC and
 * Earth, Wind & Fire. Structured multi-value tags and aligned MBIDs take priority. */
function splitArtistCredit(value){
 const text=clean(value);if(!text)return [];
 const balance=[];
 for(const char of text){if(opening.has(char))balance.push(opening.get(char));else if(closing.has(char)){if(balance.pop()!==char)return [text];}}
 if(balance.length)return [text];
 const stack=[],parts=[];let from=0;
 for(let index=0;index<text.length;index++){
  const char=text[index];if(opening.has(char)){stack.push(opening.get(char));continue;}
  if(closing.has(char)){if(stack.at(-1)===char)stack.pop();continue;}
  if(stack.length)continue;
  let length=char==='、'||([';','；'].includes(char)&&/\s/.test(text[index+1]||''))?1:0;
  if(!length&&(index===0||/\s/.test(text[index-1]))){const match=/^(?:feat\.?|ft\.?|featuring)\s+/i.exec(text.slice(index));if(match)length=match[0].length;}
  if(!length)continue;
  const part=clean(text.slice(from,index));if(part)parts.push(part);index+=length-1;from=index+1;
 }
 const tail=clean(text.slice(from));if(tail)parts.push(tail);
 return parts.length?parts:[text];
}
function references(values,display,ids=[],explicit=false){
 let names=(Array.isArray(values)?values:[]).map(value=>clean(typeof value==='object'?value?.name:value)).filter(Boolean);
 if(!names.length)names=[clean(display)||'알 수 없는 아티스트'];
 const identifiers=(Array.isArray(ids)?ids:[]).map(value=>mbid.test(String(value))?String(value).toLowerCase():'');
 // Explicit plural values and known MusicBrainz entities are authoritative,
 // including a one-value plural tag. Synthetic common.artists can use fallback splitting.
 if(!explicit&&names.length===1&&!(identifiers.length===1&&identifiers[0]))names=splitArtistCredit(names[0]);
 const aligned=identifiers.length===names.length;
 const seen=new Set();return names.flatMap((name,index)=>{const musicBrainzId=aligned?identifiers[index]:'';
  const id=hash(musicBrainzId?'musicbrainz:'+musicBrainzId:name);if(seen.has(id))return [];seen.add(id);
  return [{id,name,...(musicBrainzId?{musicBrainzId,musicbrainzId:musicBrainzId}:{})}];
 });
}
function artistTagSource(native={}){
 // Match music-metadata v11.12.3's source precedence. Only explicit artist
 // value arrays cross the worker boundary; pictures, lyrics and other raw tags do not.
 const priority=['matroska','APEv2','vorbis','ID3v2.4','ID3v2.3','ID3v2.2','exif','asf','iTunes','AIFF','ID3v1'];
 const sources=Object.entries(native).sort(([a],[b])=>(priority.indexOf(a)<0?999:priority.indexOf(a))-(priority.indexOf(b)<0?999:priority.indexOf(b)));
 const values=field=>{for(const [,tags]of sources){const names=[];for(const tag of tags||[])if(new RegExp('(?:^|:)'+field+'$').test(String(tag.id||'').toUpperCase().replace(/[ _]/g,'')))for(const value of Array.isArray(tag.value)?tag.value:[tag.value])if(typeof value==='string'&&value.trim()&&value.length<=4096)names.push(value.trim());if(names.length)return [...new Set(names)].slice(0,128);}return [];};
 const structuredArtists=values('ARTISTS'),structuredAlbumArtists=values('ALBUMARTISTS');
 return {artistsExplicit:!!structuredArtists.length,albumArtistsExplicit:!!structuredAlbumArtists.length,structuredArtists,structuredAlbumArtists};
}
function artistReferences(common,album=false,source={}){
 const track=source.structuredArtists?.length?source.structuredArtists:common.artists,albumValues=source.structuredAlbumArtists?.length?source.structuredAlbumArtists:common.albumartists;
 const hasAlbum=!!common.albumartist||!!albumValues?.length;
 const trackExplicit=!!source.artistsExplicit||!!source.structuredArtists?.length,albumExplicit=!!source.albumArtistsExplicit||!!source.structuredAlbumArtists?.length;
 return album?references(albumValues?.length?albumValues:hasAlbum?[common.albumartist]:track,common.albumartist||common.artist,hasAlbum?common.musicbrainz_albumartistid:common.musicbrainz_artistid,hasAlbum?albumExplicit:trackExplicit)
  :references(track,common.artist||common.albumartist,common.musicbrainz_artistid,trackExplicit);
}
function normalizeSong(song){
 const track=song.artists?.length?song.artists:[{name:song.artist||song.albumArtists?.[0]?.name||'알 수 없는 아티스트'}],album=song.albumArtists?.length?song.albumArtists:track;
 const ids=values=>values.map(value=>value.musicBrainzId||value.musicbrainzId||'');
 const source=song.artistTagSource||{},artists=references(source.structuredArtists?.length?source.structuredArtists:track,song.artist,ids(track),!!source.artistsExplicit||!!source.structuredArtists?.length),albumArtists=references(source.structuredAlbumArtists?.length?source.structuredAlbumArtists:album,album.map(value=>value.name).join('、'),ids(album),!!source.albumArtistsExplicit||!!source.structuredAlbumArtists?.length);
 return {...song,artists,albumArtists,artistId:artists[0].id,artistCreditsVersion:1};
}
module.exports={splitArtistCredit,references,artistReferences,artistTagSource,normalizeSong};
