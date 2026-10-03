"""Durable per-user service import completion, independent of expiring previews."""
from alembic import op
import sqlalchemy as sa
revision = 'c8b472b681fa'
down_revision = 'b914ed62c305'
branch_labels = None
depends_on = None


def upgrade():
    receipts = op.create_table('state_import_receipts',
        sa.Column('user_id', sa.String(100), primary_key=True),
        sa.Column('library_id', sa.String(36), sa.ForeignKey('libraries.id', ondelete='CASCADE'), primary_key=True),
        sa.Column('service', sa.String(20), primary_key=True),
        sa.Column('imported_at', sa.String(50), nullable=False),
        sa.Column('summary', sa.JSON(), nullable=False))
    jobs = sa.table('state_imports', sa.column('user_id', sa.String), sa.column('created_at', sa.String),
        sa.column('status', sa.String), sa.column('snapshot', sa.JSON), sa.column('result', sa.JSON))
    connection = op.get_bind()
    libraries = set(connection.execute(sa.text('SELECT id FROM libraries')).scalars())
    latest = {}
    for user, created, snapshot, result in connection.execute(sa.select(jobs.c.user_id, jobs.c.created_at,
            jobs.c.snapshot, jobs.c.result).where(jobs.c.status == 'applied').order_by(jobs.c.created_at)):
        library = snapshot.get('library_id')
        if library not in libraries:
            continue
        service = 'musicbee' if snapshot.get('source', '').startswith('MusicBee') else 'navidrome'
        latest[(user, library, service)] = {'user_id': user, 'library_id': library, 'service': service,
            'imported_at': created, 'summary': {**(result or {}), 'estimated_time': True}}
    if latest:
        connection.execute(receipts.insert(), list(latest.values()))


def downgrade():
    op.drop_table('state_import_receipts')
