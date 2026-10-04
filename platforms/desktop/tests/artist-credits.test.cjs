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
 for(const name of ['AC/DC','Earth, Wind & Fire','Simon & Garfunkel','A/B','Name feat.B'])assert.deepEqual(splitArtistCredit(name),[name]);
 const structured=artistReferences({artists:['AC/DC','Earth, Wind & Fire'],musicbrainz_artistid:[a,b]});assert.deepEqual(structured.map(r=>r.name),['AC/DC','Earth, Wind & Fire']);assert.deepEqual(structured.map(r=>r.musicBrainzId),[a,b]);
 const identified=artistReferences({artists:['Group; With Punctuation'],musicbrainz_artistid:[a]});assert.deepEqual(identified.map(r=>r.name),['Group; With Punctuation']);assert.equal(identified[0].musicBrainzId,a);
 const merged=artistReferences({artist:'名前(CV.foo)、別名(CV.bar)',artists:['名前(CV.foo)、別名(CV.bar)'],musicbrainz_artistid:[a,b]});assert.deepEqual(merged.map(r=>r.name),['名前(CV.foo)','別名(CV.bar)']);assert.deepEqual(merged.map(r=>r.musicBrainzId),[a,b]);
 assert.notEqual(artistReferences({artists:['Same name'],musicbrainz_artistid:[a]})[0].id,artistReferences({artists:['Same name'],musicbrainz_artistid:[b]})[0].id);
});
test('legacy metadata splits concatenated credits while retaining song and album identity',()=>{
 const song={id:'track-id',albumId:'album-id',artist:'名前(CV.foo)、別名(CV.bar)',artists:[{id:'combined',name:'名前(CV.foo)、別名(CV.bar)'}],albumArtists:[{id:'combined-album',name:'名前(CV.foo)、別名(CV.bar)'}]};
 const normalized=normalizeSong(song);assert.equal(normalized.id,'track-id');assert.equal(normalized.albumId,'album-id');assert.deepEqual(normalized.artists.map(r=>r.name),['名前(CV.foo)','別名(CV.bar)']);assert.deepEqual(normalized.albumArtists.map(r=>r.name),['名前(CV.foo)','別名(CV.bar)']);assert.deepEqual(normalizeSong(normalized),normalized);
});
test('explicit ALBUMARTISTS values survive common mapper gaps without exposing unrelated native tags',()=>{
 const source=artistTagSource({vorbis:[{id:'ARTISTS',value:['AC/DC','Earth, Wind & Fire']},{id:'ALBUMARTISTS',value:'Album; Name'},{id:'ALBUMARTISTS',value:'Other'},{id:'LYRICS',value:'private lyrics'},{id:'METADATA_BLOCK_PICTURE',value:Buffer.from('private picture')}]});
 assert.deepEqual(source.structuredArtists,['AC/DC','Earth, Wind & Fire']);assert.deepEqual(source.structuredAlbumArtists,['Album; Name','Other']);assert.equal(source.albumArtistsExplicit,true);assert.doesNotMatch(JSON.stringify(source),/private lyrics|private picture/);
 const refs=artistReferences({albumartist:'Combined album credit',musicbrainz_albumartistid:[a,b]},true,source);assert.deepEqual(refs.map(r=>r.name),['Album; Name','Other']);assert.deepEqual(refs.map(r=>r.musicBrainzId),[a,b]);
});
