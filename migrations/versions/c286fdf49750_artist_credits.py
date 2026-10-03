"""Independent artist identities, ordered track credits and derived metadata."""
from alembic import op
import sqlalchemy as sa

revision = 'c286fdf49750'
down_revision = 'b175ecf38649'
branch_labels = None
depends_on = None


def upgrade():
    op.create_table('artists',
        sa.Column('id', sa.String(36), primary_key=True),
        sa.Column('name', sa.Text(), nullable=False),
        sa.Column('name_key', sa.Text(), nullable=False),
        sa.Column('musicbrainz_id', sa.String(36), nullable=True, unique=True))
    op.create_table('artist_indexes',
        sa.Column('asset_id', sa.String(36), sa.ForeignKey('file_assets.id', ondelete='CASCADE'), primary_key=True),
        sa.Column('source_hash', sa.String(64), nullable=False),
        sa.Column('values', sa.JSON(), nullable=False),
        sa.Column('file_credits', sa.JSON(), nullable=False),
        sa.Column('override', sa.JSON(), nullable=True),
        sa.Column('version', sa.Integer(), nullable=False))
    op.create_table('track_artists',
        sa.Column('asset_id', sa.String(36), sa.ForeignKey('file_assets.id', ondelete='CASCADE'), primary_key=True),
        sa.Column('role', sa.String(20), primary_key=True),
        sa.Column('position', sa.Integer(), primary_key=True),
        sa.Column('release_track_id', sa.String(36), sa.ForeignKey('release_tracks.id'), nullable=False),
        sa.Column('artist_id', sa.String(36), sa.ForeignKey('artists.id'), nullable=False),
        sa.Column('credited_name', sa.Text(), nullable=False),
        sa.Column('name_key', sa.Text(), nullable=False),
        sa.Column('source', sa.String(30), nullable=False))
    op.create_index('ix_track_artists_release_track_id', 'track_artists', ['release_track_id'])
    op.create_index('ix_track_artists_artist_id', 'track_artists', ['artist_id'])


def downgrade():
    op.drop_table('track_artists')
    op.drop_table('artist_indexes')
    op.drop_table('artists')
