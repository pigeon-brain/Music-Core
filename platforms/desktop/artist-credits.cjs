const crypto=require('node:crypto');
const hash=value=>crypto.createHash('sha256').update(value).digest('hex');
const mbid=/^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$/i;
const opening=new Map([['(',')'],['（','）'],['[',']'],['［','］'],['{','}'],['｛','｝'],['「','」'],['『','』'],['【','】'],['〈','〉'],['《','》']]);
const closing=new Set(opening.values());
const clean=value=>String(value||'').trim().normalize('NFC');
const artistSourceVersion=5;
const explicitJoiner=/^(?:、|[;；]\s+|\s+(?:(?:feat|ft)\.\s*|(?:feat|ft|featuring)\s+))/i;
/** Split clear credit joiners only outside matched/nested parentheses. Ordinary
 * commas, ampersands and slashes remain part of names, including AC/DC and
 * Earth, Wind & Fire. Structured multi-value tags and aligned MBIDs take priority. */
function splitArtistCredit(value){
 const text=String(value||'').normalize('NFC'),literal=text.trim();
 if(!literal)return [];
 const stack=[],parts=[];let from=0;
 for(let index=0;index<text.length;index++){
  const char=text[index];if(opening.has(char)){stack.push(opening.get(char));continue;}
  if(closing.has(char)){if(stack.pop()!==char)return [literal];continue;}
  if(stack.length||!/[、;；\s]/.test(char))continue;
  const match=explicitJoiner.exec(text.slice(index));
  if(!match)continue;
  parts.push(text.slice(from,index).trim());index+=match[0].length-1;from=index+1;
 }
 parts.push(text.slice(from).trim());
 return stack.length||parts.some(part=>!part)?[literal]:parts;
}
function references(values,display,ids=[],explicit=false){
 let names=(Array.isArray(values)?values:[]).map(value=>clean(typeof value==='object'?value?.name:value)).filter(Boolean);
 if(!names.length)names=[clean(display)||'알 수 없는 아티스트'];
 const identifiers=(Array.isArray(ids)?ids:[]).map(value=>mbid.test(String(value))?String(value).toLowerCase():'');
 // Some files repeat one structured name while providing a single identity.
 if(explicit&&identifiers.length===1&&identifiers[0]&&names.every(name=>name===names[0]))names=[names[0]];
 // Explicit plural values and known MusicBrainz entities are authoritative,
 // including a one-value plural tag. Synthetic common.artists can use fallback splitting.
 if(!explicit&&names.length===1&&!(identifiers.length===1&&identifiers[0]))names=splitArtistCredit(names[0]);
 const aligned=identifiers.length===names.length;
 const seen=new Set();return names.flatMap((name,index)=>{const musicBrainzId=aligned?identifiers[index]:'';
  const id=hash(musicBrainzId?'musicbrainz:'+musicBrainzId:name);if(seen.has(id))return [];seen.add(id);
  return [{id,name,...(musicBrainzId?{musicBrainzId,musicbrainzId:musicBrainzId}:{})}];
 });
}
function artistTagSource(native={},common={}){
 // Match music-metadata v11.12.3's source precedence. Pass only credit fields
 // from the native tags across the worker boundary.
 const priority=['matroska','APEv2','vorbis','ID3v2.4','ID3v2.3','ID3v2.2','exif','asf','iTunes','AIFF','ID3v1'];
 const sources=Object.entries(native).sort(([a],[b])=>(priority.indexOf(a)<0?999:priority.indexOf(a))-(priority.indexOf(b)<0?999:priority.indexOf(b)));
 const fromTags=(format,tags,fields,id3Fields,keepGaps,limit=128)=>{
  const names=[];
  for(const tag of tags||[]){
   const key=String(tag.id||'').toUpperCase().replace(/[ _]/g,'');
   const id3=format.startsWith('ID3v2.')&&id3Fields.includes(key);
   if(!fields.includes(key.slice(key.lastIndexOf(':')+1))&&!id3)continue;
   for(const value of Array.isArray(tag.value)?tag.value:[tag.value]){
    const name=typeof value==='string'&&value.length<=4096?value.trim():'';
    if(name||keepGaps)names.push(name);
    if(names.length===limit)return names;
   }
  }
  return names;
 };
 const sourceFor=(fields,id3Fields=[],keepGaps=false)=>{
  for(const [format,tags]of sources){
   const names=fromTags(format,tags,fields,id3Fields,keepGaps);
   if(names.some(Boolean))return {format,tags,names};
  }
 };
 // The common mapper can choose a name and an ID from different formats.
 // Keep positional IDs with the native tag family that supplied the names.
 const structuredCredit=(field,idFields)=>{
  const source=sourceFor([field]);
  if(!source)return {names:[],ids:[]};
  const names=source.names;
  // Read one extra slot so an overlong tag can't look aligned after truncation.
  const fullNames=fromTags(source.format,source.tags,[field],[],true,129);
  const ids=fromTags(source.format,source.tags,idFields,[],true,129);
  const repeatedName=ids.length===1&&names.every(name=>name===names[0]);
  const aligned=names.length===fullNames.length&&
   (ids.length===names.length||repeatedName)&&ids.every(id=>mbid.test(id));
  return {names,ids:aligned?ids:[]};
 };
 const track=structuredCredit('ARTISTS',['MUSICBRAINZARTISTID','MUSICBRAINZ/ARTISTID']);
 const album=structuredCredit('ALBUMARTISTS',['MUSICBRAINZALBUMARTISTID','MUSICBRAINZ/ALBUMARTISTID']);
 const contributorFields=[
  ['lyricist',['LYRICIST'],['TEXT','TXT']],
  ['remixer',['REMIXER'],['TPE4','TP4']],
  ['conductor',['CONDUCTOR'],['TPE3','TP3']],
  ['featured',['FEATUREDARTIST','GUESTARTIST'],[]],
 ];
 const contributors=contributorFields.flatMap(([role,fields,id3Fields])=>{
  const source=sourceFor(fields,id3Fields);
  return source?references(source.names,'',[],true).map(artist=>({role,artist})):[];
 });
 const composer=sourceFor(['COMPOSER','©WRT','WM/COMPOSER','IMUS'],['TCOM','TCM'],true);
 const fallback=Array.isArray(common.composer)?common.composer:[common.composer];
 const composers=(composer?.names||fallback).filter(name=>typeof name==='string'&&name.length<=4096&&name.trim()).slice(0,128);
 let composerIds=[];
 // Match names and IDs from one native tag family, preserving empty slots
 // until after alignment so a malformed tag cannot shift another person's ID.
 if(composer&&composer.names.length===composers.length&&composers.length<128){
  const ids=fromTags(composer.format,composer.tags,['MUSICBRAINZCOMPOSERID','MUSICBRAINZ/COMPOSERID'],[],true);
  if(ids.length===composers.length&&ids.every(id=>mbid.test(id)))composerIds=ids;
 }
 if(composers.length)contributors.push(...references(composers,'',composerIds,true).map(artist=>({role:'composer',artist})));
 return {
  artistsExplicit:!!track.names.length,albumArtistsExplicit:!!album.names.length,
  structuredArtists:track.names,structuredArtistIds:track.names.length?track.ids:undefined,
  structuredAlbumArtists:album.names,structuredAlbumArtistIds:album.names.length?album.ids:undefined,contributors,
 };
}
function artistReferences(common,album=false,source={}){
 const track=source.structuredArtists?.length?source.structuredArtists:common.artists,albumValues=source.structuredAlbumArtists?.length?source.structuredAlbumArtists:common.albumartists;
 const hasAlbum=!!common.albumartist||!!albumValues?.length;
 const trackExplicit=!!source.artistsExplicit||!!source.structuredArtists?.length,albumExplicit=!!source.albumArtistsExplicit||!!source.structuredAlbumArtists?.length;
 const trackIds=source.structuredArtistIds??common.musicbrainz_artistid;
 const albumIds=source.structuredAlbumArtistIds??common.musicbrainz_albumartistid;
 return album?references(albumValues?.length?albumValues:hasAlbum?[common.albumartist]:track,common.albumartist||common.artist,hasAlbum?albumIds:trackIds,hasAlbum?albumExplicit:trackExplicit)
  :references(track,common.artist||common.albumartist,trackIds,trackExplicit);
}
function normalizeSong(song){
 const track=song.artists?.length?song.artists:[{name:song.artist||song.albumArtists?.[0]?.name||'알 수 없는 아티스트'}],album=song.albumArtists?.length?song.albumArtists:track;
 const ids=values=>values.map(value=>value.musicBrainzId||value.musicbrainzId||'');
 const source=song.artistTagSource||{};
 const artists=references(source.structuredArtists?.length?source.structuredArtists:track,song.artist,
  source.structuredArtistIds??ids(track),!!source.artistsExplicit||!!source.structuredArtists?.length);
 const albumArtists=references(source.structuredAlbumArtists?.length?source.structuredAlbumArtists:album,album.map(value=>value.name).join('、'),
  source.structuredAlbumArtistIds??ids(album),!!source.albumArtistsExplicit||!!source.structuredAlbumArtists?.length);
 return {...song,artists,albumArtists,artistId:artists[0].id,artistCreditsVersion:artistSourceVersion};
}
module.exports={artistSourceVersion,splitArtistCredit,references,artistReferences,artistTagSource,normalizeSong};
