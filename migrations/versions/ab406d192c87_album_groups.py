"""Non-destructive album aliases and exact replica projection."""
from alembic import op
import sqlalchemy as sa
revision='ab406d192c87'
down_revision='f271a3b68d90'
branch_labels=None
depends_on=None

def upgrade():
    op.add_column('file_assets',sa.Column('catalog_duplicate',sa.Boolean(),nullable=False,server_default=sa.false()))
    op.create_table('release_redirects',sa.Column('source_id',sa.String(36),sa.ForeignKey('releases.id'),primary_key=True),
                    sa.Column('target_id',sa.String(36),sa.ForeignKey('releases.id'),nullable=False))
    op.create_index('ix_release_redirects_target_id','release_redirects',['target_id'])

def downgrade():
    op.drop_table('release_redirects')
    op.drop_column('file_assets','catalog_duplicate')
