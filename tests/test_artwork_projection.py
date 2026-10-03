from sqlalchemy import event
from PIL import Image
from conftest import make_song


def test_cover_loads_only_its_authorized_path_and_revision_in_one_db_query(environment):
    client, root, library, app = environment
    make_song(root/'a.wav');Image.new('RGB',(600,500),'purple').save(root/'cover.png')
    client.post(f'/api/libraries/{library}/scan')
    asset=client.post('/api/catalog/query',json={}).json()['items'][0]['id']
    statements=[]
    def record(conn,cursor,statement,*args):statements.append(statement)
    event.listen(app.state.engine,'before_cursor_execute',record)
    try:
        response=client.get(f'/api/assets/{asset}/artwork?size=384')
        assert response.status_code==200
        assert len(statements)==1
        assert 'file_assets.raw_tags' not in statements[0] and 'file_assets.search_text' not in statements[0]
    finally:event.remove(app.state.engine,'before_cursor_execute',record)
    limited=client.post('/api/tokens',json={'user_id':'limited','library_ids':[]}).json()
    assert client.get(f'/api/assets/{asset}/artwork?size=384',headers={'Authorization':'Bearer '+limited['token'],'If-None-Match':response.headers['etag']}).status_code==404
