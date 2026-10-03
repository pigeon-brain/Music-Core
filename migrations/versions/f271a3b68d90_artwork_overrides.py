"""User album artwork, stored as bounded derivatives, without changing music."""
from alembic import op
import sqlalchemy as sa
revision='f271a3b68d90'
down_revision='e14507c69a82'
branch_labels=None
depends_on=None

def upgrade():
    op.create_table('artwork_overrides',sa.Column('user_id',sa.String(100),primary_key=True),
                    sa.Column('release_id',sa.String(36),sa.ForeignKey('releases.id'),primary_key=True),
                    sa.Column('data',sa.LargeBinary(),nullable=False),sa.Column('digest',sa.String(64),nullable=False))

def downgrade():
    op.drop_table('artwork_overrides')
