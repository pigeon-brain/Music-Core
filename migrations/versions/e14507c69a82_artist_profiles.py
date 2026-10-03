"""Cached artist information and redirects for inferred same-name identities."""
from alembic import op
import sqlalchemy as sa

revision='e14507c69a82'
down_revision='d0e8b32f1796'
branch_labels=None
depends_on=None

def upgrade():
    op.create_table('artist_redirects',sa.Column('source_id',sa.String(36),sa.ForeignKey('artists.id'),primary_key=True),
                    sa.Column('target_id',sa.String(36),sa.ForeignKey('artists.id'),nullable=False))
    op.create_index('ix_artist_redirects_target_id','artist_redirects',['target_id'])
    op.create_table('artist_profiles',sa.Column('artist_id',sa.String(36),sa.ForeignKey('artists.id'),primary_key=True),
                    sa.Column('values',sa.JSON(),nullable=False),sa.Column('updated_at',sa.String(50),nullable=False))

def downgrade():
    op.drop_table('artist_profiles')
    op.drop_table('artist_redirects')
