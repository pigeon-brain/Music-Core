const {test}=require('node:test'),assert=require('node:assert/strict');
const {splitArtistCredit,artistReferences,artistTagSource,normalizeSong}=require('../artist-credits.cjs');
const a='11111111-1111-4111-8111-111111111111',b='22222222-2222-4222-8222-222222222222';
test('Japanese CV credits split only outside ASCII/fullwidth/nested brackets',()=>{
 assert.deepEqual(splitArtistCredit('名前(CV.foo)、別名(CV.bar)'),['名前(CV.foo)','別名(CV.bar)']);
 assert.deepEqual(splitArtistCredit('名前（CV. foo（別名、alias；x））、別名（CV. bar）； Guest feat. Singer'),['名前（CV. foo（別名、alias；x））','別名（CV. bar）','Guest','Singer']);
 assert.deepEqual(splitArtistCredit('Name [CV. Foo; Bar]、Other【CV. Baz、Qux】'),['Name [CV. Foo; Bar]','Other【CV. Baz、Qux】']);
 assert.deepEqual(splitArtistCredit('Name(CV. Foo、Other'),['Name(CV. Foo、Other']);
});
test('literal semicolons and malformed bracket pairs never partially split names',()=>{
 for(const text of ['STEINS;GATE','STEINS；GATE','First、Second(CV. unfinished','First、Second(CV. wrong]','First) feat. Second','First〈CV. unfinished、Second'])assert.deepEqual(splitArtistCredit(text),[text]);
 assert.deepEqual(splitArtistCredit('First; Second； Third'),['First','Second','Third']);
 assert.deepEqual(splitArtistCredit('First〈CV. One、Two《Alias； Other》〉、Second《CV. Three》'),['First〈CV. One、Two《Alias； Other》〉','Second《CV. Three》']);
});
test('one explicit plural value is authoritative while synthetic common.artists still splits',()=>{
 const name='名前(CV.foo)、別名(CV.bar)',common={artist:name,artists:[name],albumartist:name,albumartists:[name]},source=artistTagSource({vorbis:[{id:'ARTISTS',value:name},{id:'ALBUMARTISTS',value:name}]});
 assert.deepEqual(artistReferences(common,false,source).map(r=>r.name),[name]);assert.deepEqual(artistReferences(common,true,source).map(r=>r.name),[name]);assert.equal(artistReferences(common).length,2);assert.equal(artistReferences(common,true).length,2);
 const preserved=normalizeSong({id:'song',albumId:'album',artist:name,artists:[{name}],albumArtists:[{name}],artistTagSource:source});assert.deepEqual(preserved.artists.map(r=>r.name),[name]);assert.deepEqual(preserved.albumArtists.map(r=>r.name),[name]);
});
test('structured artist values and aligned MusicBrainz identities protect proper names',()=>{
 for(const name of ['AC/DC','Earth, Wind & Fire','Simon & Garfunkel','A/B'])assert.deepEqual(splitArtistCredit(name),[name]);
 const structured=artistReferences({artists:['AC/DC','Earth, Wind & Fire'],musicbrainz_artistid:[a,b]});assert.deepEqual(structured.map(r=>r.name),['AC/DC','Earth, Wind & Fire']);assert.deepEqual(structured.map(r=>r.musicBrainzId),[a,b]);
 const identified=artistReferences({artists:['Group; With Punctuation'],musicbrainz_artistid:[a]});assert.deepEqual(identified.map(r=>r.name),['Group; With Punctuation']);assert.equal(identified[0].musicBrainzId,a);
 const merged=artistReferences({artist:'名前(CV.foo)、別名(CV.bar)',artists:['名前(CV.foo)、別名(CV.bar)'],musicbrainz_artistid:[a,b]});assert.deepEqual(merged.map(r=>r.name),['名前(CV.foo)','別名(CV.bar)']);assert.deepEqual(merged.map(r=>r.musicBrainzId),[a,b]);
 assert.notEqual(artistReferences({artists:['Same name'],musicbrainz_artistid:[a]})[0].id,artistReferences({artists:['Same name'],musicbrainz_artistid:[b]})[0].id);
});
test('compact dotted feature credits and incomplete separators match Core safety rules',()=>{
 assert.deepEqual(splitArtistCredit('Lead feat.Guest ft.ゲスト'),['Lead','Guest','ゲスト']);
 assert.deepEqual(splitArtistCredit('Lead (CV. Someone feat.Alias) feat.Guest'),['Lead (CV. Someone feat.Alias)','Guest']);
 for(const credit of ['Lead feat.','Lead feat.Guest feat.','Lead feat.、Guest','Lead、','Lead feat.Guest; ','Lead featuringGuest'])
  assert.deepEqual(splitArtistCredit(credit),[credit.trim()]);
});
test('repeated structured names preserve the positions of distinct MusicBrainz identities',()=>{
 const name='Same name',source=artistTagSource({vorbis:[{id:'ARTISTS',value:name},{id:'ARTISTS',value:name},
  {id:'ALBUMARTISTS',value:[name,name]},{id:'MUSICBRAINZ_ARTISTID',value:[a,b]},
  {id:'MUSICBRAINZ_ALBUMARTISTID',value:[a,b]}]});
 assert.deepEqual(source.structuredArtists,[name,name]);
 assert.deepEqual(source.structuredAlbumArtists,[name,name]);
 for(const album of [false,true]){
  const refs=artistReferences({artist:name,albumartist:name,musicbrainz_artistid:[b,a],musicbrainz_albumartistid:[b,a]},album,source);
  assert.deepEqual(refs.map(ref=>ref.musicBrainzId),[a,b]);
  assert.notEqual(refs[0].id,refs[1].id);
 }
 const repeated=[{id:'ARTISTS',value:[name,name]}];
 assert.equal(artistReferences({artist:name},false,artistTagSource({vorbis:repeated})).length,1);
 const oneId=artistTagSource({vorbis:[...repeated,{id:'MUSICBRAINZ_ARTISTID',value:a}]});
 assert.deepEqual(artistReferences({artist:name},false,oneId).map(ref=>ref.musicBrainzId),[a]);
 const literal=artistTagSource({vorbis:[{id:'ARTISTS',value:'Lead feat.Guest'}]});
 assert.deepEqual(artistReferences({artist:'Lead feat.Guest'},false,literal).map(ref=>ref.name),['Lead feat.Guest']);
});
test('legacy metadata splits concatenated credits while retaining song and album identity',()=>{
 const song={id:'track-id',albumId:'album-id',artist:'名前(CV.foo)、別名(CV.bar)',artists:[{id:'combined',name:'名前(CV.foo)、別名(CV.bar)'}],albumArtists:[{id:'combined-album',name:'名前(CV.foo)、別名(CV.bar)'}]};
 const normalized=normalizeSong(song);assert.equal(normalized.id,'track-id');assert.equal(normalized.albumId,'album-id');assert.deepEqual(normalized.artists.map(r=>r.name),['名前(CV.foo)','別名(CV.bar)']);assert.deepEqual(normalized.albumArtists.map(r=>r.name),['名前(CV.foo)','別名(CV.bar)']);assert.deepEqual(normalizeSong(normalized),normalized);
});
test('explicit ALBUMARTISTS values survive common mapper gaps without exposing unrelated native tags',()=>{
 const source=artistTagSource({vorbis:[{id:'ARTISTS',value:['AC/DC','Earth, Wind & Fire']},{id:'ALBUMARTISTS',value:'Album; Name'},{id:'ALBUMARTISTS',value:'Other'},{id:'MUSICBRAINZ_ALBUMARTISTID',value:[a,b]},{id:'LYRICS',value:'private lyrics'},{id:'METADATA_BLOCK_PICTURE',value:Buffer.from('private picture')}]});
 assert.deepEqual(source.structuredArtists,['AC/DC','Earth, Wind & Fire']);assert.deepEqual(source.structuredAlbumArtists,['Album; Name','Other']);assert.equal(source.albumArtistsExplicit,true);assert.doesNotMatch(JSON.stringify(source),/private lyrics|private picture/);
 const refs=artistReferences({albumartist:'Combined album credit'},true,source);assert.deepEqual(refs.map(r=>r.name),['Album; Name','Other']);assert.deepEqual(refs.map(r=>r.musicBrainzId),[a,b]);
});
test('gaps in native names or IDs cannot shift an identity to another credit',()=>{
 const common={musicbrainz_artistid:[a,b]};
 for(const [names,ids] of [[['One','','Two'],[a,b]],[['One','Two'],[a,'',b]],[['One','Two'],['invalid',b]]]){
  const source=artistTagSource({vorbis:[{id:'ARTISTS',value:names},{id:'MUSICBRAINZ_ARTISTID',value:ids}]});
  const artists=artistReferences(common,false,source);
  assert.deepEqual(artists.map(artist=>[artist.name,artist.musicBrainzId]),[['One',undefined],['Two',undefined]]);
 }
 const source=artistTagSource({iTunes:[{id:'----:com.apple.iTunes:ARTISTS',value:['One','One','Two']},
  {id:'----:com.apple.iTunes:MusicBrainz Artist Id',value:[a,a,b]}]});
 const artists=artistReferences(common,false,source);
 const song={artist:'One & Two',artists,albumArtists:artists,artistTagSource:source};
 assert.deepEqual(normalizeSong(song).artists,artists);
 const names=Array.from({length:128},(_,index)=>'Artist '+index);
 const ids=names.map((_,index)=>'00000000-0000-4000-8000-'+String(index).padStart(12,'0'));
 for(const extra of [[],['An unindexed artist']]){
  const tags=artistTagSource({vorbis:[{id:'ARTISTS',value:[...names,...extra]},
   {id:'MUSICBRAINZ_ARTISTID',value:ids}]});
  const refs=artistReferences({},false,tags);
  assert.equal(refs.length,128);
  assert.deepEqual(refs.map(ref=>ref.musicBrainzId),extra.length?Array(128).fill(undefined):ids);
 }
});
test('explicit role tags use format precedence and preserve whole contributor names',()=>{
 const source=artistTagSource({
  iTunes:[{id:'----:com.apple.iTunes:CONDUCTOR',value:'Orchestra & Choir'},{id:'----:com.apple.iTunes:REMIXER',value:'Lower priority'}],
  'ID3v2.4':[{id:'TEXT',value:['Writer; Duo','Writer; Duo','別名']},{id:'TPE4',value:'DJ、Mix'},{id:'USLT',value:'Unrelated lyrics'}],
  vorbis:[{id:'TEXT',value:'Unrelated text'}],
 });
 assert.deepEqual(source.contributors.map(({role,artist})=>[role,artist.name]),[
  ['lyricist','Writer; Duo'],['lyricist','別名'],['remixer','DJ、Mix'],['conductor','Orchestra & Choir'],
 ]);
 assert.doesNotMatch(JSON.stringify(source),/Unrelated|Lower priority/);
});
test('featured names and composer identities are read from their own native tag fields',()=>{
 const native={
  'ID3v2.4':[{id:'TCOM',value:['Same name','Same name']},{id:'TXXX:MusicBrainz Composer Id',value:[a,b]},
   {id:'TXXX:FEATURED ARTIST',value:'Guest; Duo'}],
  iTunes:[{id:'©wrt',value:'Other composer'},{id:'----:com.apple.iTunes:MusicBrainz Composer Id',value:a}],
 };
 const credits=artistTagSource(native).contributors;
 assert.deepEqual(credits.map(({role,artist})=>[role,artist.name,artist.musicBrainzId]),[
  ['featured','Guest; Duo',undefined],['composer','Same name',a],['composer','Same name',b],
 ]);
 assert.notEqual(credits[1].artist.id,credits[2].artist.id);
 assert.deepEqual(artistTagSource({}, {composer:['Fallback composer']}).contributors.map(c=>c.artist.name),['Fallback composer']);

 native['ID3v2.4'][0].value=['','Only named composer'];
 assert.deepEqual(artistTagSource(native).contributors.filter(c=>c.role==='composer').map(c=>[c.artist.name,c.artist.musicBrainzId]),[
  ['Only named composer',undefined],
 ]);
 native['ID3v2.4'][0].value='Only named composer';
 native['ID3v2.4'].splice(1,1);
 assert.equal(artistTagSource(native).contributors.find(c=>c.role==='composer').artist.musicBrainzId,undefined);
});
