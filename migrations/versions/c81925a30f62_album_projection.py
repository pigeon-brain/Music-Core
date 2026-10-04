"""Durable, permission-scoped album summaries for the Go query server."""
from alembic import op
import sqlalchemy as sa
from core.models import DialectJSON

revision = 'c81925a30f62'
down_revision = 'ab406d192c87'
branch_labels = None
depends_on = None


def upgrade():
    op.create_table('album_projection_scopes',
        sa.Column('id', sa.String(64), primary_key=True),
        sa.Column('libraries', DialectJSON(), nullable=False),
        sa.Column('updated_at', sa.String(50), nullable=False))
    op.create_table('album_projection_items',
        sa.Column('scope_id', sa.String(64), sa.ForeignKey('album_projection_scopes.id', ondelete='CASCADE'), primary_key=True),
        sa.Column('release_id', sa.String(36), primary_key=True),
        sa.Column('payload', DialectJSON(), nullable=False),
        *[sa.Column(k, sa.Text(), nullable=False) for k in ('title_key', 'artist_key', 'search_text')],
        *[sa.Column(k, DialectJSON(), nullable=False) for k in ('genres', 'artist_ids', 'artist_names')])
    op.create_index('ix_album_projection_title', 'album_projection_items', ['scope_id', 'title_key', 'release_id'])
    op.create_index('ix_album_projection_artist', 'album_projection_items', ['scope_id', 'artist_key', 'release_id'])


def downgrade():
    op.drop_table('album_projection_items')
    op.drop_table('album_projection_scopes')
